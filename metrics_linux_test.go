package main

import "testing"

func BenchmarkSample(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := sample(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMemoryMetrics(t *testing.T) {
	var m metrics
	if err := m.readMemory([]byte("MemTotal: 456 kB\nMemFree: 1 kB\nCached: 42 kB\n  MemAvailable: 123 kB\n")); err != nil {
		t.Fatal(err)
	}
	if m.MemoryTotalBytes != 456*1024 || m.MemoryAvailableBytes != 123*1024 {
		t.Fatal("memory fields must be measured in bytes")
	}
	for _, data := range []string{"", "MemTotal: 456 kB\n", "MemTotal: 456 kB\nMemAvailable: 123 MB\n", "MemTotal: 456 kB\nMemAvailable: bad kB\n"} {
		if err := m.readMemory([]byte(data)); err == nil {
			t.Errorf("unexpected memory sample from %q", data)
		}
	}
}
