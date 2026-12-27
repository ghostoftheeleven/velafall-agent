package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	eventAPI = windows.NewLazySystemDLL("wevtapi.dll")
	evtQuery = eventAPI.NewProc("EvtQuery")
	evtNext  = eventAPI.NewProc("EvtNext")
	evtClose = eventAPI.NewProc("EvtClose")
)

// Event handles are counted and closed without rendering the event bodies.
func countEvents(ctx context.Context, channel, query string) *int {
	// Query handles must be consumed by their creating thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	path, _ := windows.UTF16PtrFromString(channel)
	filter, _ := windows.UTF16PtrFromString(query)
	// EvtQueryChannelPath | EvtQueryReverseDirection
	result, _, _ := evtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(filter)), 0x201)
	if result == 0 {
		return nil
	}
	defer evtClose.Call(result)
	count := 0
	for count < 1000 {
		if ctx.Err() != nil {
			return nil
		}
		var events [25]uintptr
		var n uint32
		ok, _, err := evtNext.Call(result, uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), 500, 0, uintptr(unsafe.Pointer(&n)))
		if ok == 0 {
			if err == windows.ERROR_NO_MORE_ITEMS {
				return &count
			}
			return nil
		}
		if n == 0 {
			return nil
		}
		for _, handle := range events[:n] {
			evtClose.Call(handle)
		}
		count += int(n)
	}
	count = 1000
	return &count
}

func registryFlag(path, name string, on uint64) *bool {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue(name)
	if err != nil || value > 1 {
		return nil
	}
	allowed := value == on
	return &allowed
}

// This local probe is immutable. No panel-supplied values, commands, profiles,
// execution-policy changes or remote connections are involved.
const localHealthProbe = `
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$firewall = $null
$defender = $null
$status = $null
try {
 $policy = New-Object -ComObject HNetCfg.FwPolicy2
 $active = $policy.CurrentProfileTypes
 if ($active -band 7) {
   $healthy = $true
   foreach ($p in 1,2,4) {
     if (($active -band $p) -and !$policy.FirewallEnabled($p)) { $healthy = $false }
   }
   $firewall = $healthy
 }
} catch {}
try {
 $status = Defender\Get-MpComputerStatus
 if ($null -ne $status.RealTimeProtectionEnabled) {
   $defender = [bool]$status.RealTimeProtectionEnabled
 }
} catch {}
@{
 firewall=$firewall
 defender=$defender
 signatureAgeDays=$status.AntivirusSignatureAge
 lastQuickScanDays=$status.QuickScanAge
 lastFullScanDays=$status.FullScanAge
 tamperProtection=$status.IsTamperProtected
} | ConvertTo-Json -Compress
`

func readIndicators(ctx context.Context) windowsIndicators {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var data windowsIndicators
	data.RDP = registryFlag(`SYSTEM\CurrentControlSet\Control\Terminal Server`, "fDenyTSConnections", 0)
	data.NLA = registryFlag(`SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp`, "UserAuthentication", 1)
	data.UAC = registryFlag(`SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, "EnableLUA", 1)
	data.SecureBoot = registryFlag(`SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "UEFISecureBootEnabled", 1)
	data.Lockouts = countEvents(ctx, "Security", "*[System[(EventID=4740) and TimeCreated[timediff(@SystemTime) <= 900000]]]")
	data.LogClears = countEvents(ctx, "Security", "*[System[(EventID=1102) and TimeCreated[timediff(@SystemTime) <= 900000]]]")
	data.FailedLogons = countEvents(ctx, "Security", "*[System[(EventID=4625) and TimeCreated[timediff(@SystemTime) <= 900000]]]")
	data.Threats = countEvents(ctx, `Microsoft-Windows-Windows Defender/Operational`, "*[System[(EventID=1116) and TimeCreated[timediff(@SystemTime) <= 900000]]]")
	var health windowsIndicators
	if out, err := localPowerShell(ctx, localHealthProbe); err == nil && json.Unmarshal(out, &health) == nil {
		data.Defender, data.Firewall = health.Defender, health.Firewall
		data.SignatureAgeDays = validAge(health.SignatureAgeDays)
		data.LastQuickScanDays = validAge(health.LastQuickScanDays)
		data.LastFullScanDays = validAge(health.LastFullScanDays)
		data.TamperProtection = health.TamperProtection
	}
	return data
}

func validAge(days *int) *int {
	if days == nil || *days < 0 || *days > 36500 {
		return nil
	}
	return days
}

func localPowerShell(ctx context.Context, script string) ([]byte, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	command.WaitDelay = time.Second
	command.Dir = system
	command.Env = append(os.Environ(), "PSModulePath="+filepath.Join(system, "WindowsPowerShell", "v1.0", "Modules"))
	return command.Output()
}

func defenderTask(ctx context.Context, action string, start bool, started int64) string {
	name, _ := defenderPolicy(action)
	if name == "" {
		return "denied"
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	script := `
 $ErrorActionPreference='Stop'
 $svc = New-Object -ComObject Schedule.Service
 $svc.Connect()
 $task=$svc.GetFolder('\').GetTask('` + name + `')
 `
	if start {
		script += `
 if ($task.State -ne 3) { 'denied' }
 else { $null = $task.Run($null); 'running' }
 `
	} else {
		script += `
 if ($task.State -in 2,4) { 'running' }
 elseif ([DateTimeOffset]::new($task.LastRunTime).ToUnixTimeMilliseconds() -lt ` + strconv.FormatInt(started-1000, 10) + `) { 'unknown' }
 elseif ($task.LastTaskResult -eq 0) { 'succeeded' }
 else { 'failed' }
 `
	}
	data, err := localPowerShell(ctx, script)
	if err == nil {
		switch state := strings.TrimSpace(string(data)); state {
		case "running", "denied", "failed", "succeeded":
			return state
		}
	}
	return "unknown"
}
