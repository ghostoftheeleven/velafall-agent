package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const maxFrame = 4096

var jobID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type channelAuth struct {
	Type  string `json:"type"`
	Token string `json:"token"`
	capabilities
}

func readFrame(c *websocket.Conn, dest any) error {
	kind, payload, err := c.ReadMessage()
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if kind != websocket.TextMessage || decoder.Decode(dest) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid agent frame")
	}
	return nil
}

// One cancellation handler covers the handshake and all later I/O. Call the
// returned function on normal disconnect so reconnects do not retain handlers.
func closeOnCancel(ctx context.Context, c io.Closer) func() {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	return func() { stop(); c.Close() }
}

func openChannel(ctx context.Context, dial *websocket.Dialer, s state, caps capabilities, wake chan<- struct{}) (*websocket.Conn, func()) {
	if !validOrigin(s.Panel) {
		return nil, nil
	}
	c, response, err := dial.DialContext(ctx, "wss://"+strings.TrimPrefix(s.Panel, "https://")+"/api/agent/ws", nil)
	if err != nil {
		if response != nil {
			response.Body.Close()
		}
		return nil, nil
	}
	closeConn := closeOnCancel(ctx, c)
	c.SetReadLimit(maxFrame)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	var ready struct {
		Type   string `json:"type"`
		HostID int64  `json:"hostId"`
	}
	if c.WriteJSON(channelAuth{"auth", s.Secret, caps}) != nil || readFrame(c, &ready) != nil || ready.Type != "ready" || ready.HostID != s.ID {
		closeConn()
		return nil, nil
	}

	// Old panels send empty pings every 20 seconds. Only shorten the
	// deadline after seeing the new cadence on this connection.
	timeout := 65 * time.Second
	c.SetReadDeadline(time.Now().Add(timeout))
	ping := c.PingHandler()
	c.SetPingHandler(func(data string) error {
		if data == "live" {
			timeout = 18 * time.Second
		}
		c.SetReadDeadline(time.Now().Add(timeout))
		if data == "heartbeat" {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		return ping(data)
	})
	return c, closeConn
}

func reconnect(ctx context.Context, connect func(*websocket.Dialer)) {
	dial := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	delay := time.Second
	failures := 0
	for ctx.Err() == nil {
		started := time.Now()
		connect(&dial)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= 15*time.Second {
			delay = time.Second
			failures = 0
			log.Print("Канал WSS закрыт, восстанавливаем соединение с панелью")
		} else {
			failures++
			if failures == 3 {
				log.Print("Не удаётся удержать соединение WSS с панелью. Проверьте сеть и поддержку WebSocket на прокси")
			}
		}
		if !waitForPoll(ctx, delay, nil) {
			return
		}
		delay = min(delay*2, 5*time.Second)
	}
}
