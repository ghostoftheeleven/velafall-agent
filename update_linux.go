package main

import (
	"context"
	"os"
	"os/exec"
	"time"

	"velafall/agent/internal/helper"
)

func updateFiles(dir string) updatePaths {
	if dir != defaultStateDir {
		return updatePaths{}
	}
	return updatePaths{"/usr/local/bin/velafall-agent", "/etc/velafall-agent-updates/request", "/etc/velafall-agent-updates/status"}
}

func installedRelease(_ updatePaths) string { return agentRelease }

const agentUnit = "velafall-agent.service"

type systemAgent struct{}

func systemAction(action, unit string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/systemctl", action, unit).Run()
}
func (systemAgent) start() error {
	// The managed helper is a long-lived process using the same binary.
	// Reload it on upgrade and rollback without enabling an inactive service.
	var helperErr error
	if _, err := os.Stat("/etc/velafall-agent-helper.installed"); err == nil {
		helperErr = systemAction("try-restart", "velafall-agent-helper.service")
	}
	if err := systemAction("start", agentUnit); err != nil {
		return err
	}
	return helperErr
}
func (systemAgent) stop() error   { return systemAction("stop", agentUnit) }
func (systemAgent) healthy() bool { return systemAction("is-active", agentUnit) == nil }

func scheduledUpdate() {
	if os.Geteuid() != 0 {
		return
	}
	lock, err := helper.LockInstallation()
	if err != nil {
		return
	}
	defer lock.Close()
	paths := updateFiles(defaultStateDir)
	live, err := os.Stat("/proc/self/exe")
	if err != nil {
		return
	}
	installed, err := os.Stat(paths.binary)
	if err != nil || !os.SameFile(live, installed) {
		return
	}
	runUpdater(paths)
}
