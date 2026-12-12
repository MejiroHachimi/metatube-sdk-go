// Package upstream counts HTTP attempts below SDK caches, redirects and retries.
package upstream

import (
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

var total atomic.Uint64

type transport struct {
	base   http.RoundTripper
	source string
}

func Observe(base http.RoundTripper, source string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return transport{base: base, source: source}
}

func (t transport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	seq := total.Add(1)
	resp, err := t.base.RoundTrip(r)
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	// Source labels come from provider registration, never URLs or search values.
	slog.Info("metatube_upstream", "seq", seq, "source", t.source, "method", r.Method, "status", status, "headers_ms", time.Since(start).Milliseconds())
	return resp, err
}
