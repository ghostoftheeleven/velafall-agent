package main

import (
	"context"
	"testing"
)

func TestSirenaCountEventsUnknownChannel(t *testing.T) {
	if countEvents(context.Background(), "Velafall-does-not-exist", "*") != nil {
		t.Fatal("missing channel must not be reported as zero")
	}
}
