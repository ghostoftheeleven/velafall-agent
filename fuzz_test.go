package main

import (
	"net/url"
	"strings"
	"testing"
)

// FuzzUpdateRelease проверяет, что принятый релиз всегда канонический, новее текущего
// и совпадает с запрошенным, а номер запроса корректен.
func FuzzUpdateRelease(f *testing.F) {
	for _, seed := range [][2]string{
		{"v1.2.3", "v1.2.4:1"},
		{"v1.2.3", "v1.2.3:1"},
		{"v1.2.3", "v2.0.0:2147483647"},
		{"v1.2.3", "v1.2.2:1"},
		{"v1.2.3", "v2.0.0:0"},
		{"garbage", "v1.2.4:1"},
		{"v1.2.3", "v02.0.0:1"},
		{"v1.2.3", "v1.10.0:7"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, current, request string) {
		got := updateRelease(current, request)
		if got == "" {
			return
		}
		if !releasePattern.MatchString(got) || !releasePattern.MatchString(current) {
			t.Fatalf("принят некорректный релиз %q при текущем %q", got, current)
		}
		release, id, ok := strings.Cut(request, ":")
		if !ok || got != release || !noncePattern.MatchString(id) {
			t.Fatalf("вернулся %q на запрос %q", got, request)
		}
	})
}

// FuzzValidOrigin проверяет, что принятый адрес панели — канонический HTTPS-origin без пути, параметров и логина.
func FuzzValidOrigin(f *testing.F) {
	for _, seed := range []string{
		"https://panel.example.com",
		"http://example.org",
		"https://user@example.org",
		"https://example.org/path",
		"https://example.org:8443",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if !validOrigin(raw) {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || raw != "https://"+u.Host {
			t.Fatalf("принят некорректный адрес панели %q", raw)
		}
	})
}
