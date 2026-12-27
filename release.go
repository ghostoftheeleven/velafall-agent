package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Set by build.sh. Development builds cannot request release updates.
var agentRelease string

const releaseRepo = "ghostoftheeleven/velafall-agent"

var releasePattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
var noncePattern = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)

func updateRelease(current, request string) string {
	release, id, ok := strings.Cut(request, ":")
	if !ok || !noncePattern.MatchString(id) {
		return ""
	}
	if _, err := strconv.ParseInt(id, 10, 32); err != nil {
		return ""
	}
	from, to := releasePattern.FindStringSubmatch(current), releasePattern.FindStringSubmatch(release)
	if from == nil || to == nil {
		return ""
	}
	for i := 1; i < 4; i++ {
		a, _ := strconv.Atoi(from[i])
		b, _ := strconv.Atoi(to[i])
		if b > a {
			return release
		}
		if b < a {
			return ""
		}
	}
	return ""
}

func fixedGet(ctx context.Context, c *http.Client, link string, limit int64, allowAsset bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	// Retry only a transient failed GET before any local change.
	if err != nil && ctx.Err() == nil {
		resp, err = c.Do(req.Clone(ctx))
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if allowAsset && resp.StatusCode == 302 {
		dest, e := url.Parse(resp.Header.Get("Location"))
		if e != nil || dest.Scheme != "https" || dest.Host != "release-assets.githubusercontent.com" || dest.User != nil {
			return nil, errors.New("asset origin")
		}
		return fixedGet(ctx, c, dest.String(), limit, false)
	}
	if resp.StatusCode != 200 {
		return nil, errors.New("release unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, errors.New("release size")
	}
	return data, nil
}

func fetchUpdate(ctx context.Context, transport http.RoundTripper, release string) ([]byte, error) {
	if !releasePattern.MatchString(release) {
		return nil, errors.New("release version")
	}
	name := runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	c := client(transport)
	c.Timeout = 5 * time.Minute
	raw, err := fixedGet(ctx, c, "https://api.github.com/repos/"+releaseRepo+"/releases/tags/"+release, 1<<20, false)
	if err != nil {
		return nil, err
	}
	var info struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
		Assets            []struct{ Name, Digest string }
	}
	if json.Unmarshal(raw, &info) != nil || info.Tag != release || info.Draft || info.Prerelease {
		return nil, errors.New("release metadata")
	}
	digest := ""
	for _, a := range info.Assets {
		if a.Name == name {
			digest = a.Digest
			break
		}
	}
	if len(digest) != 71 || !strings.HasPrefix(digest, "sha256:") {
		return nil, errors.New("release digest")
	}
	data, err := fixedGet(ctx, c, "https://github.com/"+releaseRepo+"/releases/download/"+release+"/"+name, 24<<20, true)
	if err != nil {
		return nil, errors.New("agent download failed")
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != digest {
		return nil, errors.New("agent mismatch")
	}
	return data, nil
}
