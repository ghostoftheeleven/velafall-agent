package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"velafall/agent/internal/atomicfile"
)

type agentUpdate struct {
	Release string `json:"release"`
	State   string `json:"state"`
	Target  string `json:"target,omitempty"`
}

type updatePaths struct{ binary, request, status string }

func smallFile(path string) string { return readSmallFile(path, 0) }

func readSmallFile(path string, maxAge time.Duration) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128 {
		return ""
	}
	if age := time.Since(info.ModTime()); maxAge > 0 && (age < 0 || age > maxAge) {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil || len(data) > 128 {
		return ""
	}
	return string(data)
}

func (p updatePaths) enabled() bool {
	if p.request == "" || !releasePattern.MatchString(agentRelease) {
		return false
	}
	info, err := os.Lstat(p.request)
	return err == nil && info.Mode().IsRegular()
}

func (p updatePaths) current() *agentUpdate {
	if !p.enabled() {
		return nil
	}
	state, target, _ := strings.Cut(smallFile(p.status), " ")
	_, queued, _ := strings.Cut(p.freshRequest(), " ")
	if state == "pending" {
		if info, err := os.Lstat(p.status); err != nil || time.Since(info.ModTime()) > 10*time.Minute {
			state = "failed"
		}
	}
	if state != "pending" && queued != "" && queued != target && updateRelease(agentRelease, queued) != "" {
		state, target = "pending", queued
	}
	if (state != "pending" && state != "failed") || updateRelease("v0.0.0", target) == "" {
		state, target = "idle", ""
	}
	return &agentUpdate{agentRelease, state, target}
}

// The nonprivileged service may only write this one fixed file. Write the new
// running release only after a successful authenticated heartbeat.
func (p updatePaths) acknowledge(desired string) {
	// Recheck the file after the HTTP round trip, without rereading update status.
	if !p.enabled() {
		return
	}
	if updateRelease(agentRelease, desired) == "" {
		desired = ""
	}
	msg := agentRelease + " " + desired
	if desired == "" && smallFile(p.request) == msg {
		return
	}
	f, err := os.OpenFile(p.request, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err = f.WriteString(msg); err == nil {
		f.Sync()
	}
}

func (p updatePaths) report(value string) error {
	return atomicfile.Write(p.status, ".update-*", []byte(value), 0644)
}

type updateService interface {
	stop() error
	start() error
	healthy() bool
}

func (p updatePaths) install(s updateService, data []byte, release string, wait time.Duration) error {
	staged, err := atomicfile.Stage(p.binary, ".agent-new-*.exe", data, 0755)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	backup := p.binary + ".previous"
	// Backup before replacement. Rename is atomic on the installation volume.
	if err = os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = os.Link(p.binary, backup); err != nil {
		return err
	}
	if err = s.stop(); err != nil {
		s.start()
		return err
	}
	if err = os.Rename(staged, p.binary); err != nil {
		s.start()
		return err
	}
	if s.start() == nil {
		until := time.Now().Add(wait)
		for time.Now().Before(until) {
			if strings.HasPrefix(smallFile(p.request), release+" ") && s.healthy() {
				os.Remove(backup)
				return nil
			}
			time.Sleep(time.Second)
		}
	}
	if err = s.stop(); err != nil {
		return err
	}
	if err = os.Rename(backup, p.binary); err != nil {
		return err
	}
	if err = s.start(); err != nil {
		return err
	}
	return errors.New("agent rollback")
}

// Only a recent successful heartbeat may trigger a replacement. A stale
// request left by an offline, stopped or revoked installation is inert.
func (p updatePaths) freshRequest() string {
	return readSmallFile(p.request, 100*time.Second)
}

func runUpdater(p updatePaths) {
	raw := p.freshRequest()
	if raw == "" {
		return
	}
	current, target, _ := strings.Cut(raw, " ")
	release := updateRelease(current, target)
	state, attempted, _ := strings.Cut(smallFile(p.status), " ")
	if release == "" {
		if state == "pending" && strings.HasPrefix(attempted, current+":") && installedRelease(p) == current && (systemAgent{}).healthy() {
			p.report("idle")
		}
		return
	}
	if attempted == target {
		if state == "pending" {
			p.report("failed " + target)
		}
		return
	}
	if installedRelease(p) != current {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if p.report("pending "+target) != nil {
		return
	}
	data, err := fetchUpdate(ctx, nil, release)
	if err == nil && raw == p.freshRequest() && installedRelease(p) == current && (systemAgent{}).healthy() {
		err = p.install(systemAgent{}, data, release, 90*time.Second)
		if err == nil {
			p.report("idle")
			return
		}
	}
	p.report("failed " + target)
}
