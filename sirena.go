package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type sirenaSensor func(context.Context, bool, *sirenaJob) any

// Only aggregate counts and security indicators leave the machine.
// Nil means unknown (e.g. unavailable provider or insufficient permissions).
type windowsIndicators struct {
	Response          bool              `json:"response"`
	Job               *windowsJobResult `json:"job,omitempty"`
	SignatureAgeDays  *int              `json:"signatureAgeDays"`
	LastQuickScanDays *int              `json:"lastQuickScanDays"`
	LastFullScanDays  *int              `json:"lastFullScanDays"`
	TamperProtection  *bool             `json:"tamperProtection"`
	UAC               *bool             `json:"uac"`
	SecureBoot        *bool             `json:"secureBoot"`
	NLA               *bool             `json:"nla"`
	Lockouts          *int              `json:"lockouts"`
	LogClears         *int              `json:"logClears"`
	Enabled           bool              `json:"enabled"`
	SampledAt         int64             `json:"sampledAt"`
	WindowMinutes     int               `json:"windowMinutes"`
	Defender          *bool             `json:"defender"`
	Firewall          *bool             `json:"firewall"`
	RDP               *bool             `json:"rdp"`
	FailedLogons      *int              `json:"failedLogons"`
	Threats           *int              `json:"threats"`
}

func configureSirena(dir string, probe func(context.Context) windowsIndicators, task defenderRunner) sirenaSensor {
	marker, err := os.ReadFile(filepath.Join(dir, "plugins.enabled"))
	if err != nil || string(marker) != "sirena" {
		return nil
	}
	return windowsSensor(probe, loadResponder(dir, task))
}

// Keep resource use independent of the heartbeat frequency. After disabling,
// discard the cached sample so re-enabling starts a fresh observation.
func windowsSensor(probe func(context.Context) windowsIndicators, responder *windowsResponder) sirenaSensor {
	var mu sync.Mutex
	var last time.Time
	var data windowsIndicators
	return func(ctx context.Context, enabled bool, job *sirenaJob) any {
		mu.Lock()
		defer mu.Unlock()
		if !enabled {
			data = windowsIndicators{}
			last = time.Time{}
			return map[string]bool{"enabled": false}
		}
		result, refresh := responder.process(ctx, job, time.Now())
		if refresh || time.Since(last) >= time.Minute {
			last = time.Now()
			data = probe(ctx)
			data.Enabled, data.SampledAt, data.WindowMinutes = true, last.UnixMilli(), 15
		}
		data.Response = responder.enabled && !responder.invalid
		data.Job = result
		return data
	}
}
