package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestResourceDeltas(t *testing.T) {
	now := time.Now()
	previous := counters{at: now, total: 800, idle: 300, links: map[string]traffic{"one": {300, 900}, "reset": {300, 300}}}
	next := counters{at: now.Add(2 * time.Second), total: 900, idle: 347, links: map[string]traffic{"one": {500, 1500}, "reset": {100, 100}, "new": {1000, 1000}}}
	var m metrics
	applyCounters(&m, previous, next)
	if m.CPUPercent == nil || *m.CPUPercent != 53 || m.ReceiveRate == nil || *m.ReceiveRate != 100 || m.TransmitRate == nil || *m.TransmitRate != 300 {
		t.Fatalf("unexpected deltas %+v", m)
	}
	for _, prev := range []counters{{}, next, {at: now, total: 1000, idle: 100}} {
		var missing metrics
		applyCounters(&missing, prev, next)
		if missing.CPUPercent != nil || missing.ReceiveRate != nil {
			t.Errorf("fabricated metric %+v", missing)
		}
	}
}

func TestFirstResourceReport(t *testing.T) {
	var m metrics
	var state counters
	sampleCounters(&m, &state)
	if m.CPUCores < 1 || m.System == "" {
		t.Fatal("missing host identity")
	}
	b, err := json.Marshal(m)
	if err != nil || strings.Contains(string(b), "cpuPercent") || strings.Contains(string(b), "rxBytesPerSecond") {
		t.Fatal("first report contains a fabricated sample", err)
	}
	if len(m.Volumes) > maxVolumes {
		t.Fatal("too many volumes")
	}
	for _, v := range m.Volumes {
		if v.Free > v.Total || strings.ContainsAny(v.ID, "/\\") {
			t.Error("invalid volume")
		}
	}
}
