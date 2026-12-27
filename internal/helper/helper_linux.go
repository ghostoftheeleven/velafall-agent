// Package helper implements a deliberately narrow local service. Only a local
// administrator can approve a service, pinned by Docker ID or unit fingerprint.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"velafall/agent/internal/atomicfile"
)

const configPath = "/etc/velafall-agent.d"

var fullID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type serviceManager struct {
	docker *http.Client
	dir    string
}

func (m serviceManager) file(s Service) string {
	return filepath.Join(m.dir, s.Plugin+"@"+s.Container)
}

func (m serviceManager) approve(ctx context.Context, r Request) error {
	if !r.Service.Valid() {
		return errors.New("invalid plugin or container")
	}
	file := m.file(r.Service)
	if r.Action == "revoke" {
		return os.Remove(file)
	}
	if r.Action != "allow" {
		return errors.New("expected allow or revoke")
	}
	var item containerInfo
	var err error
	if strings.HasSuffix(r.Container, ".service") {
		item.ID, err = unitFingerprint(ctx, r)
	} else {
		item, err = m.inspect(ctx, r.Container)
	}
	if err != nil {
		return err
	}
	if err = os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	return atomicfile.Write(file, ".approval-", []byte(item.ID), 0)
}

func (m serviceManager) inventory() Reply {
	files, err := os.ReadDir(m.dir)
	if err != nil {
		return Reply{Error: "failed"}
	}
	result := Reply{OK: true}
	for _, entry := range files {
		id, name, ok := strings.Cut(entry.Name(), "@")
		s := Service{id, name}
		if ok && entry.Type().IsRegular() && s.Valid() {
			result.Services = append(result.Services, s)
			if len(result.Services) >= MaxServices {
				break
			}
		}
	}
	return result
}

func (m serviceManager) handle(ctx context.Context, r Request) Reply {
	if r.Action == "list" && r.Plugin == "" && r.Container == "" {
		return m.inventory()
	}
	denied := Reply{Error: "denied"}
	if !r.Valid() {
		return denied
	}
	allowed, err := os.ReadFile(m.file(r.Service))
	if err != nil || !fullID.Match(allowed) {
		return denied
	}
	if strings.HasSuffix(r.Container, ".service") {
		return handleUnit(ctx, r, string(allowed))
	}
	return m.handleContainer(ctx, r, string(allowed))
}

func (m serviceManager) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(42 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var r Request
	result := Reply{Error: "denied"}
	if ReadFrame(c, ServiceFrame, &r) == nil {
		result = m.handle(ctx, r)
	}
	_ = json.NewEncoder(c).Encode(result)
}

func Main(args []string) {
	if os.Geteuid() != 0 {
		log.Fatal("Требуются права администратора")
	}
	if len(args) == 1 && args[0] == "serve-task" {
		json.NewEncoder(os.Stdout).Encode(serveTask(os.Stdin))
		return
	}
	if len(args) > 0 && (args[0] == "enable-plugin" || args[0] == "disable-plugin") {
		if err := configureWorker(args); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Готово")
		return
	}
	m := serviceManager{dir: configPath, docker: dockerClient()}
	if len(args) == 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := m.approve(ctx, Request{Service{args[1], args[2]}, args[0]}); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Готово")
		return
	}
	if len(args) != 1 || args[0] != "serve" {
		log.Fatal("velafall-agent-helper allow|revoke PLUGIN CONTAINER")
	}
	m.listen()
}

func (m serviceManager) listen() {
	group, err := user.LookupGroup("velafall-agent")
	if err != nil {
		log.Fatal(err)
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil || gid <= 0 {
		log.Fatal("invalid group")
	}
	if fi, err := os.Lstat(ServiceSocket); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(ServiceSocket); err != nil {
			log.Fatal(err)
		}
	}
	l, err := net.Listen("unix", ServiceSocket)
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()
	if err = os.Chown(ServiceSocket, 0, gid); err != nil {
		log.Fatal(err)
	}
	if err = os.Chmod(ServiceSocket, 0660); err != nil {
		log.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		m.serve(c)
	}
}
