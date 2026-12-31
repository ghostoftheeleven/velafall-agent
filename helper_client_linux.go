package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"velafall/agent/internal/helper"
)

type job struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	PluginID  string `json:"pluginId"`
	Target    string `json:"target"`
	Action    string `json:"action"`
	ExpiresAt int64  `json:"expiresAt"`
}

func (j job) service() helper.Request {
	return helper.Request{Service: helper.Service{Plugin: j.PluginID, Container: j.Target}, Action: j.Action}
}

func (j job) valid(now time.Time) bool {
	return j.Type == "job" && jobID.MatchString(j.ID) && j.service().Valid() &&
		j.ExpiresAt >= now.Add(50*time.Second).UnixMilli() && j.ExpiresAt <= now.Add(3*time.Minute).UnixMilli()
}

func dialHelper(ctx context.Context, socket string) (net.Conn, func(), error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, err
	}
	return c, closeOnCancel(ctx, c), nil
}

func executeJob(ctx context.Context, dir, socket string, j job) string {
	if ctx.Err() != nil || !claim(dir, j) {
		return "denied"
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	c, closeConn, err := dialHelper(ctx, socket)
	if err != nil {
		return "failed"
	}
	defer closeConn()
	deadline, _ := ctx.Deadline()
	if c.SetDeadline(deadline) != nil || !j.valid(time.Now()) {
		return "denied"
	}
	if json.NewEncoder(c).Encode(j.service()) != nil {
		return "unknown"
	}
	var result helper.Reply
	if helper.ReadFrame(c, helper.ServiceFrame, &result) != nil {
		return "unknown"
	}
	if result.OK && (result.State == "running" || result.State == "stopped") {
		return result.State
	}
	switch result.Error {
	case "denied":
		return "denied"
	case "failed", "not_found":
		return "failed"
	}
	return "unknown"
}

func executeTask(ctx context.Context, dir, socket string, t helper.Task) helper.Result {
	now := time.Now()
	if ctx.Err() != nil || !jobID.MatchString(t.ID) || !t.Valid(now) || !remember(dir, t.ID, t.ExpiresAt, now) {
		return t.Result(125)
	}
	c, closeConn, err := dialHelper(ctx, socket)
	if err != nil {
		return t.Result(125)
	}
	defer closeConn()
	if c.SetDeadline(time.UnixMilli(t.ExpiresAt).Add(-time.Second)) != nil {
		return t.Result(125)
	}
	var frame bytes.Buffer
	enc := json.NewEncoder(&frame)
	enc.SetEscapeHTML(false)
	if enc.Encode(t) != nil || frame.Len() > helper.MaxFrame {
		return t.Result(125)
	}
	if _, err = frame.WriteTo(c); err != nil {
		return t.Result(124)
	}
	var r helper.Result
	if helper.ReadFrame(c, helper.MaxFrame, &r) != nil || r.ID != t.ID || r.Type != "pluginResult" || r.Code < 0 || r.Code > 255 {
		return t.Result(124)
	}
	return r
}

// Only forward validated descriptors. Never send local IDs, config paths or error details.
func listServices(ctx context.Context, socket string) ([]helper.Service, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, closeConn, err := dialHelper(ctx, socket)
	if err != nil {
		return nil, err
	}
	defer closeConn()
	deadline, _ := ctx.Deadline()
	if err := c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := json.NewEncoder(c).Encode(helper.Request{Action: "list"}); err != nil {
		return nil, err
	}
	var reply helper.Reply
	if helper.ReadFrame(c, helper.InventoryFrame, &reply) != nil || !reply.OK || len(reply.Services) > helper.MaxServices {
		return nil, errors.New("invalid helper inventory")
	}
	for _, s := range reply.Services {
		if !s.Valid() {
			return nil, errors.New("invalid service")
		}
	}
	slices.SortFunc(reply.Services, func(a, b helper.Service) int {
		if a.Plugin == b.Plugin {
			return strings.Compare(a.Container, b.Container)
		}
		return strings.Compare(a.Plugin, b.Plugin)
	})
	return slices.Compact(reply.Services), nil
}

func listWorkerPins(ctx context.Context, socket string, allowed []string) *map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, closeConn, err := dialHelper(ctx, socket)
	if err != nil {
		return nil
	}
	defer closeConn()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil || json.NewEncoder(conn).Encode(map[string]string{"type": "workerInventory"}) != nil {
		return nil
	}
	var result helper.Result
	if helper.ReadFrame(conn, helper.InventoryFrame, &result) != nil || result.Type != "workerInventory" || result.Code != 0 {
		return nil
	}
	pins := map[string]string{}
	for id, pin := range result.WorkerPins {
		if !slices.Contains(allowed, id) || len(pin) != 64 || strings.Trim(pin, "0123456789abcdef") != "" {
			return nil
		}
		pins[id] = pin
	}
	return &pins
}
