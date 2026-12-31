package helper

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"

	"velafall/agent/internal/atomicfile"
)

// Provisioning uses a separate socket-activated process. Local root must
// grant permission once or install each worker manually. No URL, script, command or environment comes over WSS.
const workerDir = "/etc/velafall-agent-workers"
const taskUnit = "velafall-agent-tasks.socket"

var official = []string{"amneziawg", "vless-reality", "rustdesk", "adguard-home", "stalwart-mail", "privatebin", "librespeed", "midnight-protocol", "caddy-manager", "sirena"}
var revision = regexp.MustCompile("^[0-9a-f]{40}$")

func supported(id string) bool { return slices.Contains(official, id) }

func trusted(path string, dir bool) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != 0 {
		return false
	}
	if dir {
		return info.IsDir() && info.Mode().Perm() == 0711
	}
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600
}

func workerFile(id string) string { return filepath.Join(workerDir, id+".sh") }

// EnabledPlugins captures both advertised fields from the same directory scan.
func EnabledPlugins() (ids []string, automatic bool) {
	if !trusted(workerDir, true) {
		return nil, false
	}
	automatic = trusted(automaticMarker, false)
	for _, id := range official {
		if automatic && automaticAllowed(id) || !automatic && trusted(workerFile(id), false) {
			ids = append(ids, id)
		}
	}
	return ids, automatic
}

func verifyWorker(reader io.Reader, digest string) ([]byte, error) {
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(body) == 0 || len(body) > limit || fmt.Sprintf("%x", sha256.Sum256(body)) != digest {
		return nil, errors.New("неверный файл или SHA-256 обработчика")
	}
	return body, nil
}

func configureWorker(args []string) error {
	if len(args) < 2 || !supported(args[1]) {
		return errors.New("неизвестный плагин")
	}
	id := args[1]
	disable := args[0] == "disable-plugin"
	if disable && len(args) != 2 || !disable && (len(args) != 4 || !fullID.MatchString(args[2]) || !revision.MatchString(args[3])) {
		return errors.New("enable-plugin ID SHA256 COMMIT или disable-plugin ID")
	}
	guard, err := LockInstallation()
	if err != nil {
		return err
	}
	defer guard.Close()
	if disable {
		return disableWorker(id)
	}
	if _, err = exec.LookPath("/usr/bin/python3"); err != nil {
		return errors.New("требуется python3")
	}
	if _, err = os.Lstat(workerDir); os.IsNotExist(err) {
		if err = os.Mkdir(workerDir, 0700); err != nil {
			return err
		}
		if err = os.Chmod(workerDir, 0711); err != nil {
			return err
		}
	}
	if !trusted(workerDir, true) {
		return errors.New("проверьте права каталога обработчиков")
	}
	body, err := downloadWorker(context.Background(), id, args[3], args[2], officialFile)
	if err != nil {
		return err
	}
	if _, err = systemctl(context.Background(), "enable", "--now", taskUnit); err != nil {
		return fmt.Errorf("запуск %s: %w", taskUnit, err)
	}
	if err = saveWorker(workerFile(id), body); err != nil {
		return err
	}
	if err = os.Remove(denyFile(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func disableWorker(id string) error {
	if !trusted(workerDir, true) {
		return errors.New("проверьте права каталога обработчиков")
	}
	if AutomaticPlugins() {
		if err := os.WriteFile(denyFile(id), nil, 0600); err != nil {
			return err
		}
	}
	err := os.Remove(workerFile(id))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if enabled, _ := EnabledPlugins(); len(enabled) == 0 {
		_, err = systemctl(context.Background(), "disable", "--now", taskUnit)
	}
	return err
}

func saveWorker(path string, body []byte) error {
	return atomicfile.Write(path, ".worker-*", body, 0)
}

// A change in the local file identity refreshes the handshake even if the
// permitted plugin IDs have not changed. Only digests leave the machine.
func WorkerRevision(ids []string) string {
	h := sha256.New()
	for _, id := range ids {
		if !supported(id) {
			continue
		}
		info, err := os.Lstat(workerFile(id))
		if err == nil {
			fmt.Fprintf(h, "%s %d %d %d\n", id, info.ModTime().UnixNano(), info.Size(), info.Mode())
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func installedWorkerPins() map[string]string {
	result := make(map[string]string)
	ids, _ := EnabledPlugins()
	for _, id := range ids {
		path := workerFile(id)
		if !trusted(path, false) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, (2<<20)+1))
		f.Close()
		if err == nil && n > 0 && n <= 2<<20 {
			result[id] = fmt.Sprintf("%x", h.Sum(nil))
		}
	}
	return result
}
