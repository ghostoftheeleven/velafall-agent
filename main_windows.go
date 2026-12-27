package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// The installer supplies an absolute path protected by a service-specific ACL.
const defaultStateDir = ""

func runHelper() bool { return false }

// saveJSON already flushes the temporary file. Directory handles do not
// support FlushFileBuffers on Windows.
func syncDir(string) error { return nil }

func lockRegistration(dir string) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(filepath.Join(dir, "enroll.lock"))
	if err != nil {
		return nil, err
	}
	// No sharing. Windows releases the handle even if the process is killed.
	h, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errors.New("регистрация уже выполняется")
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), "enroll.lock"), nil
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

type memoryStatusEx struct {
	Length, MemoryLoad                               uint32
	TotalPhys, AvailPhys                             uint64
	TotalPageFile, AvailPageFile                     uint64
	TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}

func (m *metrics) sampleHost() error {
	// Windows has no Linux load average. Send JSON null for load1.
	m.Platform = "windows"
	m.UptimeSeconds = uint64(windows.DurationSinceBoot() / time.Second)
	var mem memoryStatusEx
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		return err
	}
	m.MemoryTotalBytes, m.MemoryAvailableBytes = mem.TotalPhys, mem.AvailPhys
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	return windows.GetDiskFreeSpaceEx(path, &m.DiskFreeBytes, &m.DiskTotalBytes, nil)
}

func (a agent) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.monitor(ctx) }()
	defer func() { cancel(); <-done }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	for request := range requests {
		switch request.Cmd {
		case svc.Interrogate:
			status <- running
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			return false, 0
		}
	}
	return false, 0
}

func (a agent) run(_ context.Context) error {
	a.sirena = configureSirena(a.dir, readIndicators, defenderTask)
	return svc.Run("velafall-agent", a)
}

type capabilities struct {
	Managed bool `json:"managed"`
}

// Windows receives only control pings. All commands still arrive via HTTPS.
func runStream(ctx context.Context, s state, _ string, wake chan<- struct{}) {
	reconnect(ctx, func(dial *websocket.Dialer) {
		c, closeConn := openChannel(ctx, dial, s, capabilities{}, wake)
		if c == nil {
			return
		}
		defer closeConn()
		_, _, _ = c.ReadMessage()
	})
}
