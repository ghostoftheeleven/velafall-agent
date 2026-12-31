package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

func readResources(m *metrics) counters {
	var c counters
	if data, err := os.ReadFile("/proc/stat"); err == nil {
		c.total, c.idle = cpuTime(data)
	}
	if data, err := os.ReadFile("/proc/net/dev"); err == nil {
		c.links = trafficCounters(data)
	}
	// Only numeric device IDs are reported. Do not retain mount paths, addresses or interface names.
	if data, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		m.Volumes = localVolumes(data)
	}
	m.System, m.Kernel, m.DockerVersion = machineInfo()
	return c
}

func cpuTime(raw []byte) (total, idle uint64) {
	line, _, _ := bytes.Cut(raw, []byte{'\n'})
	fields := bytes.Fields(line)
	if len(fields) < 5 || string(fields[0]) != "cpu" {
		return 0, 0
	}
	// guest time is already counted in user and nice.
	for i := 1; i < len(fields) && i <= 8; i++ {
		n, err := strconv.ParseUint(string(fields[i]), 10, 64)
		if err != nil {
			return 0, 0
		}
		total += n
		if i == 4 || i == 5 {
			idle += n
		}
	}
	return total, idle
}

func trafficCounters(raw []byte) map[string]traffic {
	result := make(map[string]traffic)
	for line := range bytes.Lines(raw) {
		iface, values, ok := bytes.Cut(line, []byte{':'})
		name := string(bytes.TrimSpace(iface))
		if !ok || name == "lo" || name == "" || strings.HasPrefix(name, "veth") {
			continue
		}
		fields := bytes.Fields(values)
		if len(fields) < 9 {
			continue
		}
		rx, e1 := strconv.ParseUint(string(fields[0]), 10, 64)
		tx, e2 := strconv.ParseUint(string(fields[8]), 10, 64)
		if e1 == nil && e2 == nil {
			result[name] = traffic{rx, tx}
		}
	}
	return result
}

func localVolumes(data []byte) []volume {
	var list []volume
	seen := map[string]bool{}
	for line := range bytes.Lines(data) {
		prefix, suffix, ok := bytes.Cut(line, []byte(" - "))
		if !ok {
			continue
		}
		parts, fs := bytes.Fields(prefix), bytes.Fields(suffix)
		if len(parts) < 5 || len(fs) < 2 || !bytes.HasPrefix(fs[1], []byte("/dev/")) {
			continue
		}
		switch string(fs[0]) {
		case "ext2", "ext3", "ext4", "xfs", "btrfs", "f2fs", "vfat", "exfat":
		default:
			continue
		}
		id := string(parts[2])
		if seen[id] {
			continue
		}
		seen[id] = true
		mount := strings.ReplaceAll(string(parts[4]), "\\040", " ")
		var stat syscall.Statfs_t
		if syscall.Statfs(mount, &stat) != nil || stat.Blocks == 0 || stat.Bavail > stat.Blocks || stat.Bsize <= 0 {
			continue
		}
		list = append(list, volume{id, stat.Blocks * uint64(stat.Bsize), stat.Bavail * uint64(stat.Bsize)})
		if len(list) >= maxVolumes {
			break
		}
	}
	return list
}

// Metadata is optional, local and bounded. No Docker socket or shell is required.
type platformInfo struct{ system, kernel, docker string }

func machineInfo() (string, string, string) {
	info := readPlatform()
	return info.system, info.kernel, info.docker
}

var readPlatform = sync.OnceValue(func() platformInfo {
	var kernel, docker string
	system := "Linux"
	if raw, err := os.ReadFile("/etc/os-release"); err == nil {
		for line := range strings.Lines(string(raw)) {
			if s, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				name := strings.Trim(strings.TrimSpace(s), "\"'")
				if name != "" && len(name) <= 96 {
					system = name
				}
				break
			}
		}
	}
	if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(raw))
		if len(kernel) > 96 {
			kernel = ""
		}
	}
	if f, err := os.Open("/var/lib/dpkg/status"); err == nil {
		defer f.Close()
		docker = dockerPackage(io.LimitReader(f, 16<<20))
	}
	return platformInfo{system, kernel, docker}
})

func dockerPackage(r io.Reader) string {
	scan := bufio.NewScanner(r)
	wanted, installed := false, false
	for scan.Scan() {
		line := scan.Text()
		if strings.HasPrefix(line, "Package: ") {
			wanted = line == "Package: docker-ce" || line == "Package: docker.io"
			installed = false
		}
		if !wanted {
			continue
		}
		if line == "Status: install ok installed" {
			installed = true
		}
		if v, ok := strings.CutPrefix(line, "Version: "); ok && installed && len(v) <= 80 {
			return v
		}
	}
	return ""
}
