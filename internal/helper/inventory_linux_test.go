package helper

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOfficialInventory(t *testing.T) {
	var pins workerRelease
	if err := json.Unmarshal(bundledCatalog, &pins); err != nil {
		t.Fatal(err)
	}
	if len(pins.Workers) != len(official) {
		t.Fatal("official worker list differs from embedded catalog")
	}
	for id := range pins.Workers {
		if !pins.valid(id) || !supported(id) {
			t.Errorf("worker not permitted locally: %s", id)
		}
	}
}

func TestInventoryIsReadOnly(t *testing.T) {
	for _, extra := range []string{`,"operation":"apply"`, `,"id":"x"`, `,"payload":{}`, `,"pluginId":"rustdesk"`} {
		got := serveTask(strings.NewReader(`{"type":"workerInventory"` + extra + "}\n"))
		if got.Code != 125 || got.WorkerPins != nil {
			t.Fatal("accepted parameters for inventory")
		}
	}
	reply := serveTask(strings.NewReader("{\"type\":\"workerInventory\"}\n"))
	if reply.Type != "workerInventory" || reply.Code != 0 || reply.Stdout != "" || reply.Stderr != "" {
		t.Fatal("invalid inventory")
	}
}
