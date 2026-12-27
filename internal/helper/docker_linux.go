package helper

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
)

func dockerClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type containerInfo struct {
	ID    string `json:"Id"`
	Name  string
	State struct {
		Running    bool
		Paused     bool
		Restarting bool
		Dead       bool
	}
}

func (m serviceManager) call(ctx context.Context, method, endpoint string, out *containerInfo) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/containers/"+endpoint, nil)
	if err != nil {
		return err
	}
	res, err := m.docker.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return os.ErrNotExist
	}
	if method == http.MethodPost && (res.StatusCode == 204 || res.StatusCode == 304) {
		return nil
	}
	if res.StatusCode != 200 || out == nil {
		return errors.New("docker rejected request")
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

func (m serviceManager) inspect(ctx context.Context, name string) (containerInfo, error) {
	var item containerInfo
	err := m.call(ctx, http.MethodGet, name+"/json", &item)
	if err != nil {
		return item, err
	}
	if !fullID.MatchString(item.ID) || item.Name != "/"+name {
		return item, errors.New("container identity mismatch")
	}
	return item, nil
}

func (m serviceManager) handleContainer(ctx context.Context, r Request, id string) Reply {
	failed := Reply{Error: "failed"}
	item, err := m.inspect(ctx, r.Container)
	if errors.Is(err, os.ErrNotExist) {
		return Reply{Error: "not_found"}
	}
	if err != nil {
		return failed
	}
	if item.ID != id {
		return Reply{Error: "denied"}
	}
	if r.Action != "status" {
		endpoint := item.ID + "/" + r.Action
		if r.Action != "start" {
			endpoint += "?t=10"
		}
		if err = m.call(ctx, http.MethodPost, endpoint, nil); err != nil {
			return failed
		}
		item, err = m.inspect(ctx, r.Container)
		if err != nil || item.ID != id {
			return failed
		}
	}
	if item.State.Dead || item.State.Restarting || item.State.Paused {
		return failed
	}
	if item.State.Running {
		return Reply{OK: true, State: "running"}
	}
	return Reply{OK: true, State: "stopped"}
}
