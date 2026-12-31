package helper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const lockFile = "/run/velafall-agent-install.lock"

type Task struct {
	WorkerSHA256 string          `json:"workerSha256,omitempty"`
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	PluginID     string          `json:"pluginId"`
	Operation    string          `json:"operation"`
	Payload      json.RawMessage `json:"payload"`
	ExpiresAt    int64           `json:"expiresAt"`
}

type Result struct {
	WorkerPins map[string]string `json:"workerPins,omitempty"`
	Type       string            `json:"type"`
	ID         string            `json:"id"`
	Code       int               `json:"code"`
	Stdout     string            `json:"stdout"`
	Stderr     string            `json:"stderr"`
}

func (t Task) Result(code int) Result {
	return Result{Type: "pluginResult", ID: t.ID, Code: code}
}

func (t Task) Valid(now time.Time) bool {
	if t.Type != "pluginTask" || !supported(t.PluginID) || len(t.Payload) == 0 || t.Payload[0] != '{' || len(t.Payload) >= MaxFrame ||
		t.ExpiresAt < now.Add(10*time.Second).UnixMilli() || t.ExpiresAt > now.Add(22*time.Minute).UnixMilli() {
		return false
	}
	vpn := t.PluginID == "amneziawg" || t.PluginID == "vless-reality"
	if (!vpn || t.Operation == "update") && !fullID.MatchString(t.WorkerSHA256) {
		return false
	}
	switch t.Operation {
	case "inspect", "install", "apply", "update":
		return true
	case "sync", "poll":
		return vpn
	case "remove":
		return !vpn
	}
	return false
}

// LockInstallation serializes the updater, manual worker changes and plugin tasks.
func LockInstallation() (*os.File, error) {
	f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("уже выполняется задание или обновление")
	}
	return f, nil
}

type limitedOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (out *limitedOutput) Write(p []byte) (int, error) {
	const size = 3 << 20
	if out.buf.Len()+len(p) > size {
		out.overflow = true
		return len(p), nil
	}
	return out.buf.Write(p)
}

func executeWorker(ctx context.Context, t Task, path string) Result {
	if !t.Valid(time.Now()) {
		return t.Result(125)
	}
	// Keep the worker's stdin separate from its immutable code and arguments.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", path, t.Operation)
	cmd.Stdin = bytes.NewReader(t.Payload)
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "HOME=/root", "PANEL_IP="}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr limitedOutput
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return t.Result(125)
	}
	if ctx.Err() != nil || stdout.overflow || stderr.overflow || cmd.ProcessState.ExitCode() < 0 || errors.Is(err, exec.ErrWaitDelay) {
		return t.Result(124)
	}
	r := t.Result(cmd.ProcessState.ExitCode())
	r.Stdout = stdout.buf.String()
	r.Stderr = stderr.buf.String()
	if data, _ := json.Marshal(r); len(data) >= MaxFrame {
		return t.Result(124)
	}
	return r
}

func serveTask(reader io.Reader) Result {
	var t Task
	if ReadFrame(reader, MaxFrame, &t) != nil {
		return t.Result(125)
	}
	// This local request takes no plugin, filename, arguments or job. It never downloads or starts code.
	if t.Type == "workerInventory" && t.ID == "" && t.PluginID == "" && t.Operation == "" &&
		t.WorkerSHA256 == "" && t.ExpiresAt == 0 && t.Payload == nil {
		return Result{Type: "workerInventory", WorkerPins: installedWorkerPins()}
	}
	if !t.Valid(time.Now()) {
		return t.Result(125)
	}
	guard, err := LockInstallation()
	if err != nil {
		return t.Result(125)
	}
	defer guard.Close()
	ctx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(t.ExpiresAt).Add(-5*time.Second))
	defer cancel()
	if AutomaticPlugins() {
		if err := ensureAutomatic(ctx, t); err != nil {
			return t.Result(125)
		}
	}
	path := workerFile(t.PluginID)
	if !trusted(workerDir, true) || !trusted(path, false) {
		return t.Result(125)
	}
	if t.WorkerSHA256 != "" {
		data, err := os.ReadFile(path)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != t.WorkerSHA256 {
			return t.Result(125)
		}
	}
	return executeWorker(ctx, t, path)
}
