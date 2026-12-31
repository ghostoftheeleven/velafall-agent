package main

import (
	"strings"
	"testing"
)

func TestLinuxResources(t *testing.T) {
	total, idle := cpuTime([]byte("cpu  5 1 11 22 3 6 8 4 9 10\ncpu0 123\n"))
	if total != 60 || idle != 25 {
		t.Fatal(total, idle)
	}
	if total, _ := cpuTime([]byte("cpu invalid 1 2 3")); total != 0 {
		t.Fatal("bad stat")
	}
	links := trafficCounters([]byte("  lo: 30 1 0 0 0 0 0 0 10 2\neth0: 42 1 2 3 4 5 6 7 11 0\nveth001: 30 1 0 0 0 0 0 0 10 2"))
	if len(links) != 1 || links["eth0"] != (traffic{42, 11}) {
		t.Fatal(links)
	}
	var m metrics
	if err := m.readMemory([]byte("MemTotal: 456 kB\nMemAvailable: 4 kB\nSwapTotal: 16 kB\nSwapFree: 3 kB\n")); err != nil || m.SwapTotal == nil || *m.SwapTotal != 16384 || *m.SwapFree != 3072 {
		t.Fatal(err)
	}
	if v := dockerPackage(strings.NewReader("Package: docker.io\nStatus: deinstall ok config-files\nVersion: 1.0\nPackage: docker-ce\nStatus: install ok installed\nVersion: 2.0\n")); v != "2.0" {
		t.Fatal(v)
	}
}
