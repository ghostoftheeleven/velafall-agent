package main

import (
	"fmt"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getSystemTimes = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemTimes")

func readResources(m *metrics) counters {
	var c counters
	var idle, kernel, user uint64
	if ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		c.total, c.idle = kernel+user, idle
	}
	v := windows.RtlGetVersion()
	m.System = "Windows"
	m.Kernel = fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) == nil && table != nil {
		defer windows.FreeMibTable(unsafe.Pointer(table))
		c.links = make(map[string]traffic)
		for _, row := range unsafe.Slice(&table.Table[0], table.NumEntries) {
			if row.Type == windows.IF_TYPE_SOFTWARE_LOOPBACK || row.OperStatus != windows.IfOperStatusUp {
				continue
			}
			c.links[strconv.FormatUint(row.InterfaceLuid, 10)] = traffic{row.InOctets, row.OutOctets}
		}
	}
	drives, _ := windows.GetLogicalDrives()
	for i := 0; i < 26 && len(m.Volumes) < maxVolumes; i++ {
		if drives&(1<<i) == 0 {
			continue
		}
		id := string(rune('A'+i)) + ":"
		root, err := windows.UTF16PtrFromString(id + "\\")
		if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
			continue
		}
		var free, total uint64
		if windows.GetDiskFreeSpaceEx(root, &free, &total, nil) == nil && total > 0 && free <= total {
			m.Volumes = append(m.Volumes, volume{id, total, free})
		}
	}
	return c
}
