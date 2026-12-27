package helper

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"regexp"
)

// Both sides of the local sockets use the same schema and limits. The helper
// still validates every request independently of the unprivileged agent.
const (
	ServiceSocket  = "/run/velafall-agent-helper.sock"
	TaskSocket     = "/run/velafall-agent-tasks.sock"
	MaxServices    = 48
	ServiceFrame   = 4096
	InventoryFrame = 16 << 10
	MaxFrame       = 8 << 20
)

var pluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type Service struct {
	Plugin    string `json:"pluginId,omitempty"`
	Container string `json:"container,omitempty"`
}

func (s Service) Valid() bool {
	return pluginName.MatchString(s.Plugin) && containerName.MatchString(s.Container)
}

type Request struct {
	Service
	Action string `json:"action"`
}

func (r Request) Valid() bool {
	switch r.Action {
	case "start", "stop", "restart", "status":
		return r.Service.Valid()
	}
	return false
}

type Reply struct {
	Services []Service `json:"services,omitempty"`
	OK       bool      `json:"ok"`
	State    string    `json:"state,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// ReadFrame consumes one newline-terminated JSON message per connection.
// Grow only on overflow. Replay the prefix so every pass enforces the same
// bound, including the final newline, even if a reader returns short chunks.
func ReadFrame(r io.Reader, limit int, dst any) error {
	r = io.LimitReader(r, int64(limit))
	for size := min(limit, ServiceFrame); ; size = min(size*16, limit) {
		line, err := bufio.NewReaderSize(r, size).ReadSlice('\n')
		if err == nil {
			return json.Unmarshal(line, dst)
		}
		if err != bufio.ErrBufferFull || size >= limit {
			return err
		}
		r = io.MultiReader(bytes.NewReader(line), r)
	}
}
