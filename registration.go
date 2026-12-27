package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"velafall/agent/internal/atomicfile"
)

type state struct {
	Panel  string `json:"panel"`
	Secret string `json:"secret"`
	ID     int64  `json:"id"`
}

func (s state) save(dir string) error {
	return saveJSON(dir, "agent.json", s)
}

func saveJSON(dir, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = atomicfile.Write(filepath.Join(dir, name), ".agent-*", append(data, '\n'), 0); err != nil {
		return err
	}
	return syncDir(dir)
}

func load(dir string) (state, error) {
	var s state
	data, err := os.ReadFile(filepath.Join(dir, "agent.json"))
	if err != nil {
		return s, err
	}
	if json.Unmarshal(data, &s) == nil && validOrigin(s.Panel) && len(s.Secret) == 64 && s.ID >= 0 {
		if _, err := hex.DecodeString(s.Secret); err == nil {
			return s, nil
		}
	}
	return state{}, errors.New("повреждён файл регистрации")
}

func enroll(ctx context.Context, c *http.Client, dir, panel, token string) error {
	if !validOrigin(panel) || token == "" {
		return errors.New("укажите HTTPS-адрес панели и токен приглашения")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := lockRegistration(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := load(dir)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return err
		}
		s = state{Panel: panel, Secret: hex.EncodeToString(key)}
		// Persist before sending, so a retry after a lost response uses the same key.
		if err = s.save(dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if s.Panel != panel {
		return errors.New("агент уже настроен на другую панель")
	}
	if s.ID != 0 {
		return errors.New("агент уже зарегистрирован")
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	payload := map[string]string{"hostname": host, "secret": s.Secret, "token": token}
	var reply struct {
		ID int64 `json:"id"`
	}
	if err = post(ctx, c, panel+"/api/agent/enroll", "", payload, &reply); err != nil {
		return err
	}
	if reply.ID <= 0 {
		return errors.New("неверный идентификатор агента")
	}
	s.ID = reply.ID
	return s.save(dir)
}
