package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

// State belongs to one installation. Only the sequential HTTPS loop changes
// the schedule or reads the optional sensor. WSS requests an earlier sample.
type agent struct {
	client   *http.Client
	state    state
	dir      string
	sirena   sirenaSensor
	previous counters
}

type sirenaJob struct {
	ID        string `json:"id"`
	Action    string `json:"action"`
	ExpiresAt int64  `json:"expiresAt"`
}

type schedule struct {
	Update          string     `json:"update,omitempty"`
	SirenaJob       *sirenaJob `json:"sirenaJob,omitempty"`
	Sirena          bool       `json:"sirena,omitempty"`
	Revision        int64      `json:"revision"`
	IntervalSeconds int        `json:"intervalSeconds"`
}

func (s *schedule) apply(next schedule) {
	// Older panels omit desired. Never accept arbitrary polling frequencies.
	// A restored panel may intentionally return an earlier revision.
	if next.Revision <= 0 || next.Revision > (1<<53)-1 {
		return
	}
	switch next.IntervalSeconds {
	case 10, 20, 60:
		*s = next
	}
}

// Acknowledge settings or process a new job without waiting a full interval.
func (s schedule) delay(previous schedule, elapsed time.Duration) time.Duration {
	if s.SirenaJob != nil || s.Sirena != previous.Sirena || s.Revision != previous.Revision || s.IntervalSeconds != previous.IntervalSeconds {
		return 0
	}
	return max(0, time.Duration(s.IntervalSeconds)*time.Second-elapsed)
}

type metrics struct {
	CPUCores               int          `json:"cpuCores,omitempty"`
	CPUPercent             *float64     `json:"cpuPercent,omitempty"`
	SwapTotal              *uint64      `json:"swapTotalBytes,omitempty"`
	SwapFree               *uint64      `json:"swapFreeBytes,omitempty"`
	ReceiveRate            *uint64      `json:"rxBytesPerSecond,omitempty"`
	TransmitRate           *uint64      `json:"txBytesPerSecond,omitempty"`
	System                 string       `json:"system,omitempty"`
	Kernel                 string       `json:"kernel,omitempty"`
	DockerVersion          string       `json:"dockerVersion,omitempty"`
	Volumes                []volume     `json:"volumes,omitempty"`
	Update                 *agentUpdate `json:"update,omitempty"`
	Sirena                 any          `json:"sirena,omitempty"`
	AppliedRevision        int64        `json:"appliedRevision"`
	AppliedIntervalSeconds int          `json:"appliedIntervalSeconds"`
	Hostname               string       `json:"hostname"`
	Version                string       `json:"version"`
	Arch                   string       `json:"arch"`
	UptimeSeconds          uint64       `json:"uptimeSeconds"`
	MemoryTotalBytes       uint64       `json:"memoryTotalBytes"`
	MemoryAvailableBytes   uint64       `json:"memoryAvailableBytes"`
	Platform               string       `json:"platform,omitempty"`
	Load1                  *float64     `json:"load1"`
	DiskTotalBytes         uint64       `json:"diskTotalBytes"`
	DiskFreeBytes          uint64       `json:"diskFreeBytes"`
}

func sample() (metrics, error) {
	m := metrics{Version: version, Arch: runtime.GOARCH}
	var err error
	if m.Hostname, err = os.Hostname(); err == nil {
		err = m.sampleHost()
	}
	return m, err
}

func (a *agent) heartbeat(ctx context.Context, current *schedule) error {
	m, err := sample()
	if err != nil {
		return err
	}
	sampleCounters(&m, &a.previous)
	if a.sirena != nil {
		m.Sirena = a.sirena(ctx, current.Sirena, current.SirenaJob)
		current.SirenaJob = nil
	}
	updates := updateFiles(a.dir)
	m.Update = updates.current()
	m.AppliedRevision = current.Revision
	m.AppliedIntervalSeconds = current.IntervalSeconds
	var reply struct {
		Desired schedule `json:"desired"`
		OK      bool     `json:"ok"`
	}
	if err = post(ctx, a.client, a.state.Panel+"/api/agent/heartbeat", a.state.Secret, m, &reply); err != nil {
		return err
	}
	if !reply.OK {
		return errors.New("панель не подтвердила приём метрик")
	}
	updates.acknowledge(reply.Desired.Update)
	current.apply(reply.Desired)
	return nil
}

func (a agent) monitor(ctx context.Context) {
	wake := make(chan struct{}, 1)
	var stream sync.WaitGroup
	stream.Go(func() { runStream(ctx, a.state, a.dir, wake) })
	a.monitorLoop(ctx, wake)
	stream.Wait()
}

func (a agent) monitorLoop(ctx context.Context, wake <-chan struct{}) {
	current := schedule{IntervalSeconds: 20}
	retry := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		previous := current
		var delay time.Duration
		if err := a.heartbeat(ctx, &current); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Print(err)
			delay = retry
			retry = min(5*time.Second, retry*2)
		} else {
			retry = time.Second
			delay = current.delay(previous, time.Since(started))
		}
		if !waitForPoll(ctx, delay, wake) {
			return
		}
		// Bound repeated wake requests even if a panel misbehaves.
		if remaining := 250*time.Millisecond - time.Since(started); remaining > 0 && !waitForPoll(ctx, remaining, nil) {
			return
		}
	}
}

func waitForPoll(ctx context.Context, delay time.Duration, wake <-chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case <-wake:
	case <-time.After(delay):
	}
	return true
}
