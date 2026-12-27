package main

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"
)

const journalFile = "claims.json"

// Write before contacting the helper. A disconnect or crash after this point
// must never cause a second restart. Retain the claim past the job's lifetime.
func claim(dir string, j job) bool {
	now := time.Now()
	return j.valid(now) && remember(dir, j.ID, j.ExpiresAt, now)
}

func remember(dir, id string, expiresAt int64, now time.Time) bool {
	d, err := lockRegistration(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	claims := make(map[string]int64)
	f, err := os.Open(filepath.Join(dir, journalFile))
	if err == nil {
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 512*1024))
		if err != nil || json.Unmarshal(data, &claims) != nil || claims == nil {
			return false
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if _, ok := claims[id]; ok {
		return false
	}
	maps.DeleteFunc(claims, func(_ string, expiry int64) bool { return expiry < now.UnixMilli() })
	if len(claims) >= 4096 {
		return false
	}
	claims[id] = expiresAt + (5 * time.Minute).Milliseconds()
	return saveJSON(dir, journalFile, claims) == nil
}
