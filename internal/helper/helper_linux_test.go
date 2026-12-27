package helper

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundtrip func(*http.Request) (*http.Response, error)

func (f roundtrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestHelper(t *testing.T) {
	id := strings.Repeat("a", 64)
	mutations := 0
	d := serviceManager{dir: t.TempDir(), docker: &http.Client{Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
		status := 200
		if r.Method == "POST" {
			if r.URL.Path != "/containers/"+strings.Repeat("a", 64)+"/restart" {
				t.Fatal("unapproved action")
			}
			status = 204
			mutations++
		} else if r.URL.Path != "/containers/svc/json" {
			t.Fatal("unexpected inspection")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"Id":"%s","Name":"/svc","State":{"Running":true}}`, id)))}, nil
	})}}
	ctx := context.Background()
	r := Request{Service{"example", "svc"}, "restart"}
	if d.handle(ctx, r).Error != "denied" {
		t.Fatal("default deny")
	}
	if err := d.approve(ctx, Request{Service{"example", "svc"}, "allow"}); err != nil {
		t.Fatal(err)
	}
	if result := d.handle(ctx, r); !result.OK || result.State != "running" {
		t.Fatal(result)
	}
	for _, bad := range []Request{{Service{"example", "svc"}, "exec"}, {Service{"example", "../svc"}, "start"}, {Service{"other", "svc"}, "restart"}} {
		if d.handle(ctx, bad).Error != "denied" {
			t.Fatal(bad)
		}
	}
	id = strings.Repeat("b", 64)
	if d.handle(ctx, r).Error != "denied" {
		t.Fatal("container replacement")
	}
	if err := d.approve(ctx, Request{Service{"example", "svc"}, "revoke"}); err != nil {
		t.Fatal(err)
	}
	if mutations != 1 {
		t.Fatal(mutations)
	}
}

func TestUnitScope(t *testing.T) {
	if !unitAllowed(Request{Service{"sirena", "velafall-sirena.service"}, "status"}) {
		t.Fatal("expected plugin unit")
	}
	for _, bad := range []Request{{Service{"sirena", "ssh.service"}, "stop"}, {Service{"sirena", "velafall-panel.service"}, "restart"}, {Service{"agent", "velafall-agent.service"}, "stop"}, {Service{"../other", "velafall-../other.service"}, "restart"}} {
		if unitAllowed(bad) {
			t.Fatal("invalid unit", bad)
		}
	}
}

func TestServiceInventoryCapAndFiltering(t *testing.T) {
	m := serviceManager{dir: t.TempDir()}
	for i := 0; i < MaxServices+1; i++ {
		name := fmt.Sprintf("svc-%02d", i)
		if err := os.WriteFile(m.file(Service{"example", name}), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(m.dir, "bad@invalid name"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(m.dir, "bad@directory"), 0700); err != nil {
		t.Fatal(err)
	}
	r := m.handle(context.Background(), Request{Action: "list"})
	if !r.OK || len(r.Services) != MaxServices || r.Services[0] != (Service{"example", "svc-00"}) {
		t.Fatalf("unexpected services: %+v", r)
	}
	if m.handle(context.Background(), Request{Service{"example", "svc-00"}, "list"}).Error != "denied" {
		t.Fatal("invalid inventory arguments were accepted")
	}
}
