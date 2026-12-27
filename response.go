package main

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// All task names and commands are constants. Panel input selects one of the
// three installer-created tasks and never becomes a command or path.
func defenderPolicy(action string) (name string, cooldown time.Duration) {
	switch action {
	case "quick":
		return "Velafall-Sirena-quick", 10 * time.Minute
	case "full":
		return "Velafall-Sirena-full", 24 * time.Hour
	case "signatures":
		return "Velafall-Sirena-signatures", time.Hour
	}
	return "", 0
}

type defenderRunner func(context.Context, string, bool, int64) string

type windowsJobResult struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	State  string `json:"state"`
}

type responseJournal struct {
	Result    *windowsJobResult
	Recent    map[string]int64
	LastRun   map[string]int64
	StartedAt int64
}

type windowsResponder struct {
	dir     string
	enabled bool
	invalid bool
	journal responseJournal
	task    defenderRunner
}

func loadResponder(dir string, task defenderRunner) *windowsResponder {
	ready, _ := os.ReadFile(filepath.Join(dir, "defender.enabled"))
	r := &windowsResponder{dir: filepath.Join(dir, "sirena-state"), enabled: string(ready) == "defender", task: task}
	data, err := os.ReadFile(filepath.Join(r.dir, "journal.json"))
	if err == nil {
		r.invalid = json.Unmarshal(data, &r.journal) != nil
	} else if !os.IsNotExist(err) {
		r.invalid = true
	}
	if r.journal.LastRun == nil {
		r.journal.LastRun = map[string]int64{}
	}
	if r.journal.Recent == nil {
		r.journal.Recent = map[string]int64{}
	}
	return r
}

func (r *windowsResponder) save() error {
	return saveJSON(r.dir, "journal.json", r.journal)
}

func (r *windowsResponder) poll(ctx context.Context, now int64) bool {
	prev := r.journal.Result
	if prev == nil || prev.State != "running" {
		return false
	}
	if now-r.journal.StartedAt > (6*time.Hour + time.Minute).Milliseconds() {
		prev.State = "unknown"
	} else {
		prev.State = r.task(ctx, prev.Action, false, r.journal.StartedAt)
	}
	if prev.State == "running" {
		return false
	}
	_ = r.save()
	return true
}

// Save unknown *before* dispatch. If the machine or helper stops during
// dispatch, the same request cannot initiate another scan on restart.
func (r *windowsResponder) process(ctx context.Context, job *sirenaJob, now time.Time) (*windowsJobResult, bool) {
	j := &r.journal
	ms := now.UnixMilli()
	refresh := r.poll(ctx, ms)
	if job == nil || !jobID.MatchString(job.ID) || (j.Result != nil && j.Result.ID == job.ID) {
		return j.Result, refresh
	}
	name, cooldown := defenderPolicy(job.Action)
	if name == "" && job.Action != "audit" {
		return j.Result, refresh
	}
	result := &windowsJobResult{ID: job.ID, Action: job.Action, State: "denied"}
	if job.ExpiresAt <= ms || job.ExpiresAt > now.Add(time.Hour).UnixMilli() {
		return result, refresh
	}
	if recent := j.Recent[job.ID]; recent > ms {
		result.State = "unknown"
		return result, refresh
	}
	if j.Result != nil && j.Result.State == "running" {
		return result, refresh
	}
	if job.Action == "audit" {
		result.State = "succeeded"
		j.Result = result
		return result, true
	}
	if !r.enabled || r.invalid || ms-j.LastRun[job.Action] < cooldown.Milliseconds() {
		return result, refresh
	}
	maps.DeleteFunc(j.Recent, func(_ string, until int64) bool { return until <= ms })
	j.Recent[job.ID] = job.ExpiresAt
	j.LastRun[job.Action] = ms
	j.StartedAt = ms
	j.Result = result
	result.State = "unknown"
	if err := r.save(); err != nil {
		result.State = "denied"
		return result, refresh
	}
	result.State = r.task(ctx, job.Action, true, j.StartedAt)
	_ = r.save()
	return result, refresh
}
