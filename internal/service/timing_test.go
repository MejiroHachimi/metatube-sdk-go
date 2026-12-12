package service

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/metatube-community/metatube-sdk-go/internal/imagetiming"
)

func TestJobTimingIsPerComputeAndExcludesRequestData(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)
	g := NewGateway(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stages := imagetiming.From(r.Context())
		stages.Fetch = 17 * time.Millisecond
		stages.Encode = 3 * time.Millisecond
		w.Header().Set("Content-Type", "image/webp")
		w.Write([]byte("webp"))
	}), testConfig(), nil, nil)
	id := strings.Repeat("a", 32)
	for range 2 {
		r := httptest.NewRequest("GET", "/v1/images/primary/FANZA/privateID?pos=1", nil)
		r.Header.Set("X-Request-ID", id)
		r.Header.Set("Authorization", "private-credential")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	var event map[string]any
	lines := bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n"))
	if len(lines) > 2 || (len(lines) == 2 && !bytes.Contains(lines[1], []byte(`"msg":"metatube_memory"`))) {
		t.Fatal("unexpected additional events", logs.String())
	}
	if json.Unmarshal(lines[0], &event) != nil || strings.Contains(logs.String(), "private") ||
		event["request_id"] != id || event["msg"] != "metatube_job" || event["status"] != float64(200) ||
		event["queue_ms"] == nil || event["sdk_ms"] == nil || event["fetch_ms"] != float64(17) || event["encode_ms"] != float64(3) {
		t.Fatal("expected one timing event without request data", logs.String())
	}
}
