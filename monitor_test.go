package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPollDelay(t *testing.T) {
	s := schedule{Revision: 3, IntervalSeconds: 60}
	if s.delay(s, 7*time.Second) != 53*time.Second || s.delay(s, 70*time.Second) != 0 {
		t.Fatal("sampling duration must count toward the interval")
	}
	for _, next := range []schedule{
		{Revision: 2, IntervalSeconds: 60},
		{Revision: 3, IntervalSeconds: 20},
		{Revision: 3, IntervalSeconds: 60, Sirena: true},
		{Revision: 3, IntervalSeconds: 60, SirenaJob: &sirenaJob{}},
	} {
		if next.delay(s, 0) != 0 {
			t.Errorf("delayed settings acknowledgement: %+v", next)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitForPoll(ctx, time.Hour, nil) {
		t.Fatal("canceled poll continued")
	}
}

func TestIndependentHeartbeatSensors(t *testing.T) {
	// Two installations share a transport but never their optional sensor.
	var messages []metrics
	c := client(testTransport(func(req *http.Request) (*http.Response, error) {
		var m metrics
		if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, m)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}))
	base := agent{client: c, state: state{Panel: "https://panel.invalid", Secret: "local"}}
	withSensor := base
	calls := 0
	withSensor.sirena = func(ctx context.Context, enabled bool, job *sirenaJob) any {
		calls++
		if !enabled || job == nil || job.Action != "audit" {
			t.Fatal("lost sensor settings")
		}
		return map[string]bool{"enabled": true}
	}
	s := schedule{Revision: 1, IntervalSeconds: 20, Sirena: true, SirenaJob: &sirenaJob{Action: "audit"}}
	for _, a := range []agent{withSensor, base} {
		if err := a.heartbeat(context.Background(), &s); err != nil {
			t.Fatal(err)
		}
	}
	if len(messages) != 2 || calls != 1 || s.SirenaJob != nil || messages[0].Sirena == nil || messages[1].Sirena != nil {
		t.Fatal("a sensor or job leaked across installations")
	}
}
