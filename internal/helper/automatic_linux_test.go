package helper

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestBundledCatalog(t *testing.T) {
	var pins struct {
		Commit  string            `json:"commit"`
		Workers map[string]string `json:"workers"`
	}
	if err := json.Unmarshal(bundledCatalog, &pins); err != nil {
		t.Fatal(err)
	}
	for _, id := range official {
		if catalogCommit(bundledCatalog, id, pins.Workers[id]) == "" {
			t.Fatal(id)
		}
	}
	// A corrupt download must not trigger another lookup in the public catalog.
	const id = "midnight-protocol"
	var requests []string
	get := func(_ context.Context, path string) (io.ReadCloser, error) {
		requests = append(requests, path)
		return io.NopCloser(strings.NewReader("wrong bytes")), nil
	}
	if _, err := fetchAutomatic(t.Context(), id, pins.Workers[id], get); err == nil ||
		!slices.Equal(requests, []string{pins.Commit + "/plugins/" + id + "/worker.sh"}) {
		t.Fatalf("bundled worker: requests %v, error %v", requests, err)
	}
}

func withPrevious(current, prior string) string {
	return strings.TrimSuffix(current, "}") + `,"previous":` + prior + "}"
}

func TestAutomaticWorkerVerification(t *testing.T) {
	const script = "echo hello"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
	commit := strings.Repeat("b", 40)
	previous := strings.Repeat("c", 40)
	manifest := fmt.Sprintf(`{"abi":1,"commit":"%s","workers":{"sirena":"%s"}}`, commit, digest)
	older := strings.Replace(manifest, commit, previous, 1)
	newer := strings.Replace(manifest, digest, strings.Repeat("e", 64), 1)
	index := []string{"main/extensions.json"}
	currentPath := []string{index[0], commit + "/plugins/sirena/worker.sh"}
	previousPath := []string{index[0], previous + "/plugins/sirena/worker.sh"}
	tests := []struct {
		name, id, hash, index, worker string
		requests                      []string
		ok                            bool
	}{
		{"new official version", "sirena", digest, manifest, script, currentPath, true},
		{"mismatched bytes", "sirena", digest, manifest, script + "!", currentPath, false},
		{"unlisted digest", "sirena", strings.Repeat("a", 64), manifest, script, index, false},
		{"wrong plugin", "privatebin", digest, manifest, script, index, false},
		{"invalid commit", "sirena", digest, strings.Replace(manifest, commit, "main", 1), script, index, false},
		{"wrong ABI", "sirena", digest, strings.Replace(manifest, "1", "2", 1), script, index, false},
		{"missing pin", "amneziawg", "", manifest, script, nil, false},
		{"unapproved plugin", "../sirena", digest, manifest, script, nil, false},
		{"previous release", "sirena", digest, withPrevious(newer, older), script, previousPath, true},
		{"corrupt previous worker", "sirena", digest, withPrevious(newer, older), script + "!", previousPath, false},
		{"current wins", "sirena", digest, withPrevious(manifest, older), script, currentPath, true},
		{"no retry after bad bytes", "sirena", digest, withPrevious(manifest, older), "bad", currentPath, false},
		{"bad optional field", "sirena", digest, withPrevious(manifest, "false"), script, currentPath, true},
		{"only one previous release", "sirena", digest, withPrevious(newer, withPrevious(newer, older)), script, index, false},
		{"previous hash not listed", "sirena", strings.Repeat("a", 64), withPrevious(newer, older), script, index, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests []string
			get := func(_ context.Context, path string) (io.ReadCloser, error) {
				requests = append(requests, path)
				if path == "main/extensions.json" {
					return io.NopCloser(strings.NewReader(tt.index)), nil
				}
				return io.NopCloser(strings.NewReader(tt.worker)), nil
			}
			worker, err := fetchAutomatic(t.Context(), tt.id, tt.hash, get)
			if (err == nil) != tt.ok || (tt.ok && string(worker) != script) || !slices.Equal(requests, tt.requests) {
				t.Fatalf("requests %v, want %v, error %v", requests, tt.requests, err)
			}
		})
	}
}

func TestPreviousRequiresBothEntries(t *testing.T) {
	digest := strings.Repeat("a", 64)
	commit := strings.Repeat("b", 40)
	template := `{"abi":1,"commit":"%s","workers":{"sirena":"%s"}}`
	current := fmt.Sprintf(template, commit, strings.Repeat("c", 64))
	previous := fmt.Sprintf(template, strings.Repeat("d", 40), digest)
	for _, invalid := range []string{
		`{}`, `{"abi":1}`, `{"commit":"bad"}`,
		strings.Replace(previous, `"abi":1`, `"abi":2`, 1),
		strings.Replace(previous, "sirena", "rustdesk", 1),
		fmt.Sprintf(template, "main", digest),
		fmt.Sprintf(template, commit, ""),
		fmt.Sprintf(template, commit, strings.Repeat("z", 64)),
	} {
		for _, data := range []string{withPrevious(current, invalid), withPrevious(invalid, previous)} {
			if got := catalogCommit([]byte(data), "sirena", digest); got != "" {
				t.Fatalf("unexpected commit %q for %s", got, data)
			}
		}
	}
}
