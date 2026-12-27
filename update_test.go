package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStrictReleaseUpgrade(t *testing.T) {
	for _, v := range []string{"v1.2.4:1", "v1.10.0:2147483647", "v2.0.0:1"} {
		if updateRelease("v1.2.3", v) == "" {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"v1.2.3:1", "v1.2.2:1", "v1.1.99:1", "v0.9.9:1", "v2.0.0:0", "v2.0.0:2147483648", "v2.0.0:1:2", "v02.0.0:1", "v2.0.0", "v2.0.0:../1", "https://example.org", "v2.0.0-beta:1"} {
		if updateRelease("v1.2.3", v) != "" {
			t.Fatal(v)
		}
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestOfficialReleaseOnly(t *testing.T) {
	name := runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("binary")))
	for _, mode := range []string{"success", "wrong arch", "invalid digest", "redirect", "draft", "wrong tag", "tampered"} {
		t.Run(mode, func(t *testing.T) {
			transport := testTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" {
					t.Fatal("secret sent")
				}
				status := 200
				h := make(http.Header)
				body := ""
				switch r.URL.String() {
				case "https://api.github.com/repos/ghostoftheeleven/velafall-agent/releases/tags/v1.2.3":
					tag, n, d := "v1.2.3", name, digest
					if mode == "wrong arch" {
						n += "x"
					}
					if mode == "invalid digest" {
						d = "sha256:1"
					}
					if mode == "wrong tag" {
						tag = "v1.2.4"
					}
					body = fmt.Sprintf(`{"tag_name":"%s","draft":%t,"assets":[{"name":"%s","digest":"%s"}]}`, tag, mode == "draft", n, d)
				case "https://github.com/ghostoftheeleven/velafall-agent/releases/download/v1.2.3/" + name:
					status = 302
					h.Set("Location", "https://release-assets.githubusercontent.com/asset")
					if mode == "redirect" {
						h.Set("Location", "https://example.com/asset")
					}
				case "https://release-assets.githubusercontent.com/asset":
					body = "binary"
					if mode == "tampered" {
						body += "!"
					}
				default:
					t.Fatal(r.URL)
				}
				return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			data, err := fetchUpdate(context.Background(), transport, "v1.2.3")
			if (err == nil) != (mode == "success") || (err == nil && string(data) != "binary") {
				t.Fatal(err)
			}
		})
	}
}

type fakeUpdate struct {
	p       updatePaths
	starts  int
	confirm bool
}

func (*fakeUpdate) stop() error   { return nil }
func (*fakeUpdate) healthy() bool { return true }
func (s *fakeUpdate) start() error {
	s.starts++
	if s.confirm {
		return os.WriteFile(s.p.request, []byte("v1.1.0 "), 0600)
	}
	return nil
}

func TestUpdateHeartbeatRollback(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		d := t.TempDir()
		p := updatePaths{filepath.Join(d, "agent"), filepath.Join(d, "request"), filepath.Join(d, "status")}
		if err := os.WriteFile(p.binary, []byte("old"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.request, []byte("v1.0.0 v1.1.0:42"), 0600); err != nil {
			t.Fatal(err)
		}
		if p.freshRequest() == "" {
			t.Fatal("missing request")
		}
		old := time.Now().Add(-24 * time.Hour)
		if err := os.Chtimes(p.request, old, old); err != nil || p.freshRequest() != "" {
			t.Fatal("stale request")
		}
		s := &fakeUpdate{p: p, confirm: confirm}
		err := p.install(s, []byte("new"), "v1.1.0", time.Second)
		if confirm {
			if err != nil || s.starts != 1 || smallFile(p.binary) != "new" {
				t.Fatal("upgrade", err)
			}
		} else if err == nil || s.starts != 2 || smallFile(p.binary) != "old" {
			t.Fatal("rollback", err)
		}
	}
}

func TestVersionSync(t *testing.T) {
	raw, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatal(err)
	}
	ver := strings.TrimSpace(string(raw))
	if !releasePattern.MatchString("v" + ver) {
		t.Fatalf("invalid VERSION: %q", ver)
	}
	if ver != version {
		t.Fatalf("VERSION %q != main.go version %q", ver, version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	wantHeader := "## v" + ver + " "
	found := false
	for _, line := range strings.Split(string(changelog), "\n") {
		if strings.HasPrefix(line, "## v") {
			if strings.HasPrefix(line, wantHeader) {
				found = true
			}
			break
		}
	}
	if !found {
		t.Fatalf("CHANGELOG.md must start with %q", wantHeader)
	}
}

func TestUpdateStateAndConsent(t *testing.T) {
	before := agentRelease
	t.Cleanup(func() { agentRelease = before })
	agentRelease = "v2.1.3"
	dir := t.TempDir()
	p := updatePaths{request: filepath.Join(dir, "request"), status: filepath.Join(dir, "status")}
	const desired = "v2.2.0:41"
	expect := func(state, target string) {
		t.Helper()
		if got := p.current(); got == nil || *got != (agentUpdate{agentRelease, state, target}) {
			t.Fatalf("got %+v, want %s %s", got, state, target)
		}
	}
	// The installer, never a heartbeat, enables updates.
	p.acknowledge(desired)
	if p.current() != nil {
		t.Fatal("update request created without permission")
	}
	if err := os.WriteFile(p.request, nil, 0600); err != nil {
		t.Fatal(err)
	}
	expect("idle", "")
	p.acknowledge(desired)
	if got := smallFile(p.request); got != agentRelease+" "+desired {
		t.Fatal(got)
	}
	expect("pending", desired)
	// Preserve the failure of the same request even if it is still queued.
	if err := p.report("pending " + desired); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(p.status, stale, stale); err != nil {
		t.Fatal(err)
	}
	expect("failed", desired)
	p.acknowledge("v2.2.0:42")
	expect("pending", "v2.2.0:42")
	if err := p.report("idle"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p.request, stale, stale); err != nil {
		t.Fatal(err)
	}
	expect("idle", "")
	p.acknowledge("v2.0.0:43")
	if got := smallFile(p.request); got != agentRelease+" " {
		t.Fatal("downgrade request persisted")
	}
	if err := os.Remove(p.request); err != nil {
		t.Fatal(err)
	}
	p.acknowledge(desired)
	if _, err := os.Stat(p.request); !os.IsNotExist(err) || p.current() != nil {
		t.Fatal("updates were re-enabled after revocation")
	}
}
