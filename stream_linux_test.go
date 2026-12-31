package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"velafall/agent/internal/helper"
)

func testJob() job {
	return job{"job", "01a69571-514b-4d16-add2-ac387fcbff99", "vless-reality", "dementia-xray", "restart", time.Now().Add(2 * time.Minute).UnixMilli()}
}

func TestPluginModeChange(t *testing.T) {
	// The same workers can be enabled individually or by automatic mode.
	h := localHelpers{services: filepath.Join(t.TempDir(), "absent.sock")}
	previous := h.capabilities()
	previous.Automatic = !previous.Automatic
	if !h.changed(t.Context(), previous) {
		t.Fatal("stale autoPlugins flag would persist until an unrelated reconnect")
	}
}

func TestStreamRoundTrip(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "helper.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(5 * time.Second))
			var req map[string]string
			if json.NewDecoder(c).Decode(&req) == nil && req["action"] == "list" && len(req) == 1 {
				fmt.Fprintln(c, `{"ok":true,"services":[{"pluginId":"vless-reality","container":"dementia-xray","secret":"not for the panel"}]}`)
				c.Close()
				continue
			}
			hits.Add(1)
			if len(req) != 3 || req["action"] != "restart" || req["container"] != "dementia-xray" || req["pluginId"] != "vless-reality" {
				t.Error("unsafe helper protocol")
			}
			fmt.Fprintln(c, `{"ok":true,"state":"running","details":"not for the panel"}`)
			c.Close()
		}
	}()
	const token = "secret"
	j := testJob()
	checked := make(chan bool, 2)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := false
		defer func() { checked <- ok }()
		if r.URL.RequestURI() != "/api/agent/ws" || r.Header.Get("Authorization") != "" {
			return
		}
		upgrader := websocket.Upgrader{}
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(4 * time.Second))
		var auth map[string]any
		if c.ReadJSON(&auth) != nil || auth["type"] != "auth" || auth["token"] != token || auth["managed"] != true {
			return
		}
		services, _ := json.Marshal(auth["services"])
		if string(services) != `[{"container":"dementia-xray","pluginId":"vless-reality"}]` {
			return
		}
		c.WriteJSON(map[string]any{"type": "ready", "hostId": 4})
		c.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second))
		pong := false
		c.SetPongHandler(func(string) error { pong = true; return nil })
		for i := 0; i < 2; i++ {
			want := "denied"
			if i == 0 && hits.Load() == 0 {
				want = "running"
			}
			c.WriteJSON(j)
			var reply map[string]string
			if c.ReadJSON(&reply) != nil || len(reply) != 3 || reply["id"] != j.ID || reply["type"] != "result" || reply["result"] != want || !pong {
				return
			}
		}
		ok = true
	}))
	defer srv.Close()
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		localHelpers{dir: dir, services: socket}.stream(ctx, &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}, state{srv.URL, token, 4}, capabilities{Managed: true}, nil)
		select {
		case ok := <-checked:
			if !ok {
				t.Error("wrong wire payload")
			}
		case <-ctx.Done():
			t.Error("timeout")
		}
		cancel()
	}
	if hits.Load() != 1 {
		t.Fatalf("executed %d times", hits.Load())
	}
}

func TestStreamRejectsUntrustedTargets(t *testing.T) {
	for _, change := range []func(*job){
		func(j *job) { j.ID = "../../state" },
		func(j *job) { j.Action = "exec" },
		func(j *job) { j.Action = "" },
		func(j *job) { j.Target = "/bin/bash" },
		func(j *job) { j.PluginID = "invalid name" },
		func(j *job) { j.ExpiresAt = time.Now().Add(30 * time.Second).UnixMilli() },
		func(j *job) { j.ExpiresAt = time.Now().Add(time.Hour).UnixMilli() },
	} {
		j := testJob()
		change(&j)
		if claim(t.TempDir(), j) {
			t.Errorf("accepted invalid job: %+v", j)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, journalFile), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if claim(dir, testJob()) {
		t.Fatal("ignored corrupt claim file")
	}
}

func TestStreamAuthBoundary(t *testing.T) {
	for _, mode := range []string{"monitor", "host-mismatch", "redirect", "extra-fields"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if mode == "redirect" {
					http.Redirect(w, r, "/other", 307)
					return
				}
				upgrader := websocket.Upgrader{}
				c, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(2 * time.Second))
				var auth map[string]any
				if c.ReadJSON(&auth) != nil || auth["managed"] != (mode != "monitor") {
					t.Error("unexpected capability")
					return
				}
				id := 4
				if mode == "host-mismatch" {
					id = 5
				}
				c.WriteJSON(map[string]any{"type": "ready", "hostId": id})
				frame, _ := json.Marshal(testJob())
				if mode == "extra-fields" {
					frame = []byte(strings.TrimSuffix(string(frame), "}") + `,"script":"bad"}`)
				}
				c.WriteMessage(websocket.TextMessage, frame)
				if _, _, err = c.ReadMessage(); err == nil {
					t.Error("processed invalid request")
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			localHelpers{dir: dir}.stream(ctx, &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}, state{srv.URL, "secret", 4}, capabilities{Managed: mode != "monitor"}, nil)
			if requests.Load() != 1 {
				t.Error("unexpected request count")
			}
			if _, err := os.Stat(filepath.Join(dir, journalFile)); !os.IsNotExist(err) {
				t.Error("invalid claim")
			}
		})
	}
}

func TestProvisionClaim(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "task.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := helper.Task{ID: testJob().ID, PluginID: "vless-reality", Type: "pluginTask", Operation: "apply", ExpiresAt: time.Now().Add(21 * time.Minute).UnixMilli(), Payload: json.RawMessage(`{"config":"` + strings.Repeat("x", 70000) + `"}`)}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var sent helper.Task
		if json.NewDecoder(c).Decode(&sent) != nil || sent.Operation != req.Operation || string(sent.Payload) != string(req.Payload) {
			t.Error("wrong task contents")
			return
		}
		json.NewEncoder(c).Encode(sent.Result(0))
	}()
	if r := executeTask(ctx, dir, socket, req); r.Code != 0 || r.ID != req.ID || r.Type != "pluginResult" {
		t.Fatal(r)
	}
	if r := executeTask(ctx, dir, socket, req); r.Code != 125 {
		t.Fatal("replayed task")
	}
	if claim(dir, testJob()) {
		t.Fatal("shared journal accepted same id")
	}
	data, err := os.ReadFile(filepath.Join(dir, journalFile))
	if err != nil || len(data) > 100 {
		t.Fatal("unexpected claim data")
	}
}

func TestTaskWSS(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "tasks.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := helper.Task{ID: testJob().ID, PluginID: "amneziawg", Type: "pluginTask", Operation: "sync", ExpiresAt: time.Now().Add(21 * time.Minute).UnixMilli(), Payload: json.RawMessage(`{"config":"` + strings.Repeat("x", 70000) + `"}`)}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var sent helper.Task
		if json.NewDecoder(c).Decode(&sent) != nil || sent.Operation != req.Operation || string(sent.Payload) != string(req.Payload) {
			t.Error("wrong task contents")
			return
		}
		result := sent.Result(0)
		result.Stdout = "ok"
		json.NewEncoder(c).Encode(result)
	}()
	checked := make(chan bool, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := false
		defer func() { checked <- ok }()
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(4 * time.Second))
		var auth struct {
			PluginTasks []string `json:"pluginTasks"`
		}
		if c.ReadJSON(&auth) != nil || len(auth.PluginTasks) != 1 || auth.PluginTasks[0] != req.PluginID {
			return
		}
		c.WriteJSON(map[string]any{"type": "ready", "hostId": 4})
		c.WriteJSON(req)
		var result helper.Result
		if c.ReadJSON(&result) != nil || result.ID != req.ID || result.Code != 0 || result.Stdout != "ok" {
			return
		}
		req.PluginID = "vless-reality"
		c.WriteJSON(req)
		_, _, err = c.ReadMessage()
		ok = err != nil
	}))
	defer srv.Close()
	localHelpers{dir: dir, tasks: socket}.stream(ctx, &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}, state{srv.URL, "secret", 4}, capabilities{Managed: true, Plugins: []string{"amneziawg"}}, nil)
	select {
	case ok := <-checked:
		if !ok {
			t.Fatal("task WSS contract")
		}
	case <-ctx.Done():
		t.Fatal("timeout")
	}
}

func TestStreamCancellationWithActiveTask(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "tasks.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task := helper.Task{ID: testJob().ID, Type: "pluginTask", PluginID: "amneziawg", Operation: "inspect", Payload: json.RawMessage("{}"), ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var auth channelAuth
		if c.ReadJSON(&auth) != nil || !auth.Managed || !auth.Automatic {
			t.Error("missing plugin permissions")
			return
		}
		c.WriteJSON(map[string]any{"type": "ready", "hostId": 4})
		c.WriteJSON(task)
		c.ReadMessage()
	}))
	defer srv.Close()
	h := localHelpers{dir: dir, tasks: socket}
	dial := &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.stream(ctx, dial, state{srv.URL, "local", 4}, capabilities{Managed: true, Automatic: true, Plugins: []string{task.PluginID}}, nil)
	}()
	ln.(*net.UnixListener).SetDeadline(time.Now().Add(4 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	var sent helper.Task
	if json.NewDecoder(conn).Decode(&sent) != nil || sent.ID != task.ID {
		t.Fatal("expected an active task")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not wait for or cancel its workers")
	}
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("helper was not disconnected: %v", err)
	}
	if claim(dir, testJob()) {
		t.Fatal("disconnect lost the shared claim")
	}
}

func TestWorkerPinInventory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pins.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	digest := strings.Repeat("a", 64)
	for _, id := range []string{"rustdesk", "unexpected"} {
		done := make(chan bool, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				done <- false
				return
			}
			defer conn.Close()
			var m map[string]any
			ok := json.NewDecoder(conn).Decode(&m) == nil && len(m) == 1 && m["type"] == "workerInventory"
			err = json.NewEncoder(conn).Encode(helper.Result{Type: "workerInventory", WorkerPins: map[string]string{id: digest}})
			done <- ok && err == nil
		}()
		pins := listWorkerPins(t.Context(), path, []string{"rustdesk"})
		if !<-done {
			t.Fatal("inventory protocol")
		}
		if id == "rustdesk" && (pins == nil || (*pins)[id] != digest) {
			t.Fatal("missing pin")
		}
		if id != "rustdesk" && pins != nil {
			t.Fatal("unexpected worker")
		}
	}
}
