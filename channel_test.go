package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWakeDuringLongInterval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	beats := make(chan struct{}, 8)
	sendPing := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/heartbeat" {
			fmt.Fprint(w, `{"ok":true,"desired":{"revision":1,"intervalSeconds":60}}`)
			beats <- struct{}{}
			return
		}
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		var auth map[string]any
		if c.ReadJSON(&auth) != nil || auth["managed"] != false {
			return
		}
		c.WriteJSON(map[string]any{"type": "ready", "hostId": 4})
		c.WriteControl(websocket.PingMessage, []byte("live"), time.Now().Add(time.Second))
		select {
		case <-sendPing:
		case <-ctx.Done():
			return
		}
		c.WriteControl(websocket.PingMessage, []byte("heartbeat"), time.Now().Add(time.Second))
		c.ReadMessage()
	}))
	defer server.Close()
	wake := make(chan struct{}, 1)
	s := state{server.URL, "secret", 4}
	transport := server.Client().Transport.(*http.Transport)
	c, closeConn := openChannel(ctx, &websocket.Dialer{TLSClientConfig: transport.TLSClientConfig}, s, capabilities{}, wake)
	if c == nil {
		t.Fatal("handshake")
	}
	defer closeConn()
	go c.ReadMessage()
	done := make(chan struct{})
	a := agent{client: client(transport), state: s}
	go func() { defer close(done); a.monitorLoop(ctx, wake) }()
	defer func() { cancel(); <-done }()
	for i := 0; i < 2; i++ {
		select {
		case <-beats:
		case <-ctx.Done():
			t.Fatal("missing initial heartbeat or settings acknowledgement")
		}
	}
	select {
	case <-beats:
		t.Fatal("unexpected heartbeat from keepalive")
	case <-time.After(350 * time.Millisecond):
	}
	start := time.Now()
	close(sendPing)
	select {
	case <-beats:
		t.Log("wake to HTTPS", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Fatal("did not wake")
	}
}

func TestHeartbeatRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
			return
		}
		cancel()
	}))
	agent{client: server.Client(), state: state{server.URL, "secret", 4}}.monitorLoop(ctx, nil)
	server.Close()
	if calls != 2 {
		t.Fatal("no retry after temporary failure")
	}
}

func TestChannelCancellation(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(fmt.Sprintf("ready=%v", ready), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			closed := make(chan struct{})
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(closed)
				c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(4 * time.Second))
				var auth map[string]any
				if c.ReadJSON(&auth) != nil || len(auth) != 3 || auth["type"] != "auth" || auth["token"] != "local" || auth["managed"] != false {
					t.Error("unexpected monitoring capabilities")
					return
				}
				if ready {
					c.WriteJSON(map[string]any{"type": "ready", "hostId": 4})
				} else {
					cancel()
				}
				if _, _, err := c.ReadMessage(); err == nil {
					t.Error("unexpected command")
				}
			}))
			defer srv.Close()
			dial := &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}
			c, release := openChannel(ctx, dial, state{srv.URL, "local", 4}, capabilities{}, nil)
			if c != nil {
				defer release()
			}
			if (c != nil) != ready {
				t.Fatal("unexpected handshake outcome")
			}
			cancel()
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("socket not closed on cancellation")
			}
		})
	}
}
