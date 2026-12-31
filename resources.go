package main

import (
	"math"
	"runtime"
	"time"
)

// Previous samples belong to one monitor loop. Counter resets and the first sample
// never produce a fabricated zero or a rate since machine boot.
type counters struct {
	at          time.Time
	total, idle uint64
	links       map[string]traffic
}

type traffic struct{ rx, tx uint64 }

type volume struct {
	ID    string `json:"id"`
	Total uint64 `json:"totalBytes"`
	Free  uint64 `json:"freeBytes"`
}

const maxVolumes = 16

func sampleCounters(m *metrics, previous *counters) {
	m.CPUCores = runtime.NumCPU()
	current := readResources(m)
	current.at = time.Now()
	applyCounters(m, *previous, current)
	*previous = current
}

func applyCounters(m *metrics, old, sample counters) {
	elapsed := sample.at.Sub(old.at).Seconds()
	if old.at.IsZero() || elapsed < 0.1 {
		return
	}
	if old.total > 0 && sample.total > old.total && sample.idle >= old.idle {
		total, idle := sample.total-old.total, sample.idle-old.idle
		if idle <= total {
			cpu := math.Round(1000*float64(total-idle)/float64(total)) / 10
			m.CPUPercent = &cpu
		}
	}
	var rx, tx float64
	hasLink := false
	for name, link := range sample.links {
		prev, ok := old.links[name]
		if !ok || link.rx < prev.rx || link.tx < prev.tx {
			continue
		}
		rx += float64(link.rx - prev.rx)
		tx += float64(link.tx - prev.tx)
		hasLink = true
	}
	if hasLink && rx/elapsed < 1<<53 && tx/elapsed < 1<<53 {
		in, out := uint64(math.Round(rx/elapsed)), uint64(math.Round(tx/elapsed))
		m.ReceiveRate, m.TransmitRate = &in, &out
	}
}
