package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"velafall/agent/internal/helper"
)

type request struct {
	job
	WorkerSHA256 string          `json:"workerSha256,omitempty"`
	Operation    string          `json:"operation,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

func (r request) task() helper.Task {
	return helper.Task{WorkerSHA256: r.WorkerSHA256, Type: r.Type, ID: r.ID, PluginID: r.PluginID, Operation: r.Operation, Payload: r.Payload, ExpiresAt: r.ExpiresAt}
}

func (r request) allowed(plugins []string) bool {
	if !jobID.MatchString(r.ID) {
		return false
	}
	switch r.Type {
	case "job":
		return r.Payload == nil && r.Operation == ""
	case "pluginTask":
		return slices.Contains(plugins, r.PluginID) && r.Action == "" && r.Target == ""
	}
	return false
}

type localHelpers struct {
	dir, services, tasks string
}

type capabilities struct {
	revision   string
	WorkerPins *map[string]string `json:"workerPins,omitempty"`
	Managed    bool               `json:"managed"`
	Automatic  bool               `json:"autoPlugins,omitempty"`
	Plugins    []string           `json:"pluginTasks,omitempty"`
	Services   []helper.Service   `json:"services,omitempty"`
}

func (h localHelpers) capabilities() capabilities {
	plugins, automatic := helper.EnabledPlugins()
	// An independent worker remains enabled even if the lifecycle socket is down.
	if len(plugins) == 0 {
		info, err := os.Lstat(h.services)
		if err != nil || info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			return capabilities{}
		}
	}
	return capabilities{Managed: true, Plugins: plugins, Automatic: automatic, revision: helper.WorkerRevision(plugins)}
}

func (h localHelpers) changed(ctx context.Context, previous capabilities) bool {
	next := h.capabilities()
	if next.Managed != previous.Managed || next.revision != previous.revision || next.Automatic != previous.Automatic || !slices.Equal(next.Plugins, previous.Plugins) {
		return true
	}
	if !next.Managed {
		return false
	}
	services, err := listServices(ctx, h.services)
	return err == nil && !slices.Equal(services, previous.Services)
}

// A slow local inventory read must not block pings or an outstanding result.
func (h localHelpers) watch(ctx context.Context, previous capabilities, changed chan<- struct{}) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if h.changed(ctx, previous) {
				close(changed)
				return
			}
		}
	}
}

// A single writer serializes operations. Reconnect for new permissions only
// once the active operation has replied.
func (h localHelpers) dispatch(ctx context.Context, c *websocket.Conn, requests <-chan request, changed <-chan struct{}) {
	defer c.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
			return
		case j := <-requests:
			var response any
			if j.Type == "pluginTask" {
				response = executeTask(ctx, h.dir, h.tasks, j.task())
			} else {
				result := executeJob(ctx, h.dir, h.services, j.job)
				response = map[string]string{"type": "result", "id": j.ID, "result": result}
			}
			c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if c.WriteJSON(response) != nil {
				return
			}
		}
	}
}

func (h localHelpers) stream(ctx context.Context, dial *websocket.Dialer, s state, caps capabilities, wake chan<- struct{}) {
	if !validOrigin(s.Panel) {
		return
	}
	if caps.Managed {
		caps.Services, _ = listServices(ctx, h.services)
	}
	c, closeConn := openChannel(ctx, dial, s, caps, wake)
	if c == nil {
		return
	}
	if len(caps.Plugins) > 0 {
		c.SetReadLimit(helper.MaxFrame)
	}
	jobs, cancel := context.WithCancel(ctx)
	changed := make(chan struct{})
	requests := make(chan request)
	var workers sync.WaitGroup
	workers.Go(func() { h.watch(jobs, caps, changed) })
	workers.Go(func() { h.dispatch(jobs, c, requests, changed) })
	defer func() { cancel(); closeConn(); workers.Wait() }()
	// Continue reading pings while the sole worker waits for the helper.
	for {
		var j request
		if readFrame(c, &j) != nil || !caps.Managed || !j.allowed(caps.Plugins) {
			return
		}
		select {
		case requests <- j:
		case <-jobs.Done():
			return
		case <-time.After(time.Second):
			return // concurrent dispatch violates the serial queue protocol
		}
	}
}

func runStream(ctx context.Context, s state, dir string, wake chan<- struct{}) {
	h := localHelpers{dir, helper.ServiceSocket, helper.TaskSocket}
	reconnect(ctx, func(dial *websocket.Dialer) {
		caps := h.capabilities()
		if len(caps.Plugins) > 0 {
			caps.WorkerPins = listWorkerPins(ctx, h.tasks, caps.Plugins)
		}
		h.stream(ctx, dial, s, caps, wake)
	})
}
