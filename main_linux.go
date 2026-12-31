package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"velafall/agent/internal/helper"
)

const defaultStateDir = "/var/lib/velafall-agent"

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func lockRegistration(dir string) (*os.File, error) {
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}

	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("регистрация уже выполняется")
	}

	return lock, nil
}

func (m *metrics) sampleHost() error {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return err
	}
	m.DiskTotalBytes = stat.Blocks * uint64(stat.Bsize)
	m.DiskFreeBytes = stat.Bavail * uint64(stat.Bsize)
	var uptime, load float64
	for file, dest := range map[string]*float64{"/proc/uptime": &uptime, "/proc/loadavg": &load} {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if _, err = fmt.Sscan(string(data), dest); err != nil {
			return err
		}
	}
	m.Load1 = &load
	m.UptimeSeconds = uint64(uptime)
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	return m.readMemory(data)
}

func (m *metrics) readMemory(data []byte) error {
	found := 0
	for line := range bytes.Lines(data) {
		namePrefix := bytes.TrimSpace(line)
		if !bytes.HasPrefix(namePrefix, []byte("Mem")) && !bytes.HasPrefix(namePrefix, []byte("Swap")) {
			continue
		}
		var name, unit string
		var kb uint64
		if _, err := fmt.Sscan(string(line), &name, &kb, &unit); err != nil || unit != "kB" {
			continue
		}
		switch name {
		case "SwapTotal:":
			v := kb * 1024
			m.SwapTotal = &v
		case "SwapFree:":
			v := kb * 1024
			m.SwapFree = &v
		case "MemTotal:":
			m.MemoryTotalBytes = kb * 1024
			found++
		case "MemAvailable:":
			m.MemoryAvailableBytes = kb * 1024
			found++
		}
	}
	if m.SwapFree == nil || m.SwapTotal == nil || *m.SwapFree > *m.SwapTotal {
		m.SwapTotal, m.SwapFree = nil, nil
	}
	if found != 2 {
		return errors.New("нет данных о памяти")
	}
	return nil
}

func runHelper() bool {
	if filepath.Base(os.Args[0]) == "velafall-agent-helper" {
		helper.Main(os.Args[1:])
		return true
	}

	return false
}

func (a agent) run(ctx context.Context) error {
	a.monitor(ctx)
	return nil
}
