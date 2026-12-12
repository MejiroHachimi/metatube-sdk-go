package service

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/metatube-community/metatube-sdk-go/internal/upstream"
)

type idleCounter struct {
	http.RoundTripper
	closed int
}

func (c *idleCounter) CloseIdleConnections() { c.closed++ }

func TestCloseIdleConnectionsPassesThrough(t *testing.T) {
	base := &idleCounter{}
	client := &http.Client{Transport: upstream.Observe(base, "test")}
	client.CloseIdleConnections()
	if base.closed != 1 {
		t.Fatal("idle connections not released")
	}
}

func TestAttemptsIncludeRedirectWithoutLoggingRequestData(t *testing.T) {
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	defer slog.SetDefault(old)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret" {
			http.Redirect(w, r, "/done?token=secret", 302)
			return
		}
		w.WriteHeader(200)
	}))
	defer s.Close()
	client := s.Client()
	client.Transport = upstream.Observe(client.Transport, "test")
	response, err := client.Get(s.URL + "/secret")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if strings.Count(b.String(), "metatube_upstream") != 2 || strings.Contains(b.String(), "secret") || !strings.Contains(b.String(), `"status":302`) || !strings.Contains(b.String(), `"status":200`) {
		t.Fatal("incorrect redirect accounting")
	}
}
