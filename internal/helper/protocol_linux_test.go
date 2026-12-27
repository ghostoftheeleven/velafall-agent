package helper

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadFrameBoundaries(t *testing.T) {
	// Cover the small buffer and the fallback. The last byte must be a newline.
	const limit = 2 * ServiceFrame
	for _, size := range []int{32, ServiceFrame - 1, ServiceFrame, ServiceFrame + 1, limit - 1, limit, limit + 1} {
		body := strings.Repeat("x", size-3)
		frame := `"` + body + "\"\n"
		var got string
		err := ReadFrame(iotest.OneByteReader(strings.NewReader(frame+"extra")), limit, &got)
		if size > limit {
			if err == nil {
				t.Fatal("accepted oversized message")
			}
		} else if err != nil || got != body {
			t.Fatalf("frame size %d: %v", size, err)
		}
		if ReadFrame(strings.NewReader(strings.TrimSuffix(frame, "\n")), limit, &got) == nil {
			t.Fatalf("accepted unterminated frame size %d", size)
		}
	}
	for _, frame := range []string{"{} {}\n", "bad\n", "\n"} {
		if ReadFrame(strings.NewReader(frame), ServiceFrame, &Request{}) == nil {
			t.Errorf("expected a single JSON object, got %q", frame)
		}
	}
}

func TestServiceRequestWire(t *testing.T) {
	for _, tt := range []struct {
		request Request
		json    string
		valid   bool
	}{
		{Request{Action: "list"}, `{"action":"list"}`, false},
		{Request{Service{"sirena", "velafall-sirena.service"}, "status"}, `{"pluginId":"sirena","container":"velafall-sirena.service","action":"status"}`, true},
	} {
		data, err := json.Marshal(tt.request)
		if err != nil || string(data) != tt.json || tt.request.Valid() != tt.valid {
			t.Errorf("wrong service request %s (%v)", data, err)
		}
	}
}

func BenchmarkReadPluginResult(b *testing.B) {
	data := []byte("{\"type\":\"pluginResult\",\"id\":\"01a69571-514b-4d16-add2-ac387fcbff99\",\"code\":0,\"stdout\":\"ok\"}\n")
	b.ReportAllocs()
	for b.Loop() {
		var result Result
		if err := ReadFrame(bytes.NewReader(data), MaxFrame, &result); err != nil || result.Stdout != "ok" {
			b.Fatal(err)
		}
	}
}
