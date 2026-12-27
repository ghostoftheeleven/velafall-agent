package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"
)

func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && raw == "https://"+u.Host
}

func client(transport http.RoundTripper) *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Never log the URL, headers or underlying transport error.
func connectionError(err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var network net.Error
	switch {
	case errors.As(err, &dns):
		return errors.New("не удалось определить адрес панели (DNS)")
	case errors.As(err, &cert):
		return errors.New("не удалось проверить сертификат панели (TLS)")
	case errors.As(err, &network) && network.Timeout():
		return errors.New("истекло время ожидания ответа панели")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("панель отклонила подключение")
	default:
		return errors.New("нет соединения с панелью, проверьте адрес и сертификат HTTPS")
	}
}

func post(ctx context.Context, c *http.Client, endpoint, secret string, payload, output any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := c.Do(req)
	if err != nil {
		return connectionError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ответ панели HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, output) != nil {
		return errors.New("ошибка формата ответа панели")
	}
	return nil
}
