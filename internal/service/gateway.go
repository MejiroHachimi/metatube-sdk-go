package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metatube-community/metatube-sdk-go/imageutil"
	"github.com/metatube-community/metatube-sdk-go/internal/imagetiming"
)

var errNotFound = errors.New("not found")

const maxResponseBytes = 16 << 20

type response struct {
	expires time.Time
	status  int
	header  http.Header
	body    []byte
}
type capture struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (c *capture) Header() http.Header { return c.header }
func (c *capture) WriteHeader(s int) {
	if c.status == 0 {
		c.status = s
	}
}
func (c *capture) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = 200
	}
	if c.body.Len()+len(b) > maxResponseBytes {
		c.overflow = true
		return 0, fmt.Errorf("response too large")
	}
	return c.body.Write(b)
}
func errorResponse(code int, message string) response {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": message}})
	header := http.Header{"Content-Type": []string{"application/json; charset=utf-8"}, "Cache-Control": []string{"no-store"}}
	if code == http.StatusServiceUnavailable {
		header.Set("Retry-After", "1")
	}
	return response{status: code, header: header, body: b}
}

type Gateway struct {
	lastMemoryLog atomic.Int64
	next          http.Handler
	cache         *imageCache
	imageMu       sync.Mutex
	images        map[string]*imageWork
	imageJobs     chan struct{}
	budget        *imageutil.Budget
	metadataMu    sync.Mutex
	metadata      map[metadataKey]*metadataWork
	metadataJobs  chan struct{}
	waiters       chan struct{}
	slots         chan struct{}
	searchSlots   chan struct{}
	config        Config
	excluded      map[string]bool
	validateImage func(*http.Request) error
	ready         func(context.Context) error
}

func NewGateway(next http.Handler, c Config, checkImage func(*http.Request) error, ready func(context.Context) error) *Gateway {
	excluded := map[string]bool{}
	for _, s := range c.ExcludedGenres {
		if s = genreKey(s); s != "" {
			excluded[s] = true
		}
	}
	if c.ImagePixelBudget == 0 {
		c.ImagePixelBudget = 6_000_000
	}
	if c.MaxWaitingRequests == 0 {
		c.MaxWaitingRequests = 128
	}
	return &Gateway{
		images: make(map[string]*imageWork), imageJobs: make(chan struct{}, c.MaxConcurrent+c.ImageQueueSize),
		budget:   imageutil.NewBudget(c.ImagePixelBudget),
		metadata: make(map[metadataKey]*metadataWork), metadataJobs: make(chan struct{}, c.MaxConcurrent+c.MetadataQueueSize),
		waiters: make(chan struct{}, c.MaxWaitingRequests), next: next, cache: newImageCache(c.CacheBytes, c.CacheTTL),
		slots: make(chan struct{}, c.MaxConcurrent), searchSlots: make(chan struct{}, (c.MaxConcurrent+1)/2),
		config: c, excluded: excluded, validateImage: checkImage, ready: ready,
	}
}
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		writeResponse(w, r, errorResponse(405, "method not allowed"))
		return
	}
	switch r.URL.Path {
	case "/healthz":
		writeResponse(w, r, jsonResponse(map[string]any{"status": "ok"}))
		return
	case "/readyz":
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if g.ready != nil && g.ready(ctx) != nil {
			writeResponse(w, r, errorResponse(503, "database not ready"))
		} else {
			writeResponse(w, r, jsonResponse(map[string]any{"status": "ready"}))
		}
		return
	case "/openapi.json":
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "HEAD" {
			_, _ = w.Write(openapiJSON)
		}
		return
	case "/docs", "/docs/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		if r.Method != "HEAD" {
			_, _ = w.Write(docsHTML)
		}
		return
	}
	// Clone URL before normalizing parameters; callers may reuse their request.
	r = r.Clone(r.Context())
	u := *r.URL
	r.URL = &u
	image, err := validate(r)
	if err != nil {
		code := 400
		message := err.Error()
		if errors.Is(err, errNotFound) {
			code = 404
			message = "endpoint not found"
		}
		writeResponse(w, r, errorResponse(code, message))
		return
	}
	if !image && r.Method == "HEAD" {
		w.Header().Set("Allow", "GET")
		writeResponse(w, r, errorResponse(405, "method not allowed"))
		return
	}
	key := r.URL.Path + "?" + r.URL.RawQuery
	if image {
		if v, ok := g.cache.get(key); ok {
			v.header = v.header.Clone()
			v.header.Set("X-Cache", "HIT")
			writeResponse(w, r, v)
			return
		}
	}
	if r.Context().Err() != nil {
		return
	}
	// Bound clients waiting on shared work as well as distinct SDK jobs.
	select {
	case g.waiters <- struct{}{}:
		defer func() { <-g.waiters }()
	default:
		writeResponse(w, r, errorResponse(503, "too many waiting requests; retry later"))
		return
	}
	if image {
		work := g.startImage(key, r)
		if work == nil {
			writeResponse(w, r, errorResponse(503, "image queue full; retry later"))
			return
		}
		defer g.leaveImage(key, work)
		select {
		case <-work.done:
			v := work.value
			if v.status == 200 {
				v.header = v.header.Clone()
				v.header.Set("X-Cache", "MISS")
			}
			writeResponse(w, r, v)
		case <-work.ctx.Done():
			writeResponse(w, r, errorResponse(504, "image request timed out"))
		case <-r.Context().Done():
			return
		}
		return
	}
	metadataKey := metadataKey{url: key, authorization: sha256.Sum256([]byte(r.Header.Get("Authorization")))}
	work := g.startMetadata(metadataKey, r)
	if work == nil {
		writeResponse(w, r, errorResponse(503, "metadata queue full; retry later"))
		return
	}
	defer g.leaveMetadata(metadataKey, work)
	select {
	case <-work.done:
		writeResponse(w, r, work.value)
	case <-work.ctx.Done():
		writeResponse(w, r, errorResponse(504, "upstream request timed out"))
	case <-r.Context().Done():
		return
	}
}

// Match route.getSearch: a provider name or a direct URL bypasses fan-out.
func searchesAllProviders(r *http.Request) bool {
	if r.URL.Path != "/v1/movies/search" && r.URL.Path != "/v1/actors/search" {
		return false
	}
	query := r.URL.Query()
	if query.Get("provider") != "" {
		return false
	}
	_, err := url.ParseRequestURI(query.Get("q"))
	return err != nil
}

func (g *Gateway) compute(r *http.Request, image bool) (out response) {
	// One event per SDK job, not per subscriber. Use only the opaque ID
	// supplied by MediaCenter, never request paths, queries or credentials.
	started := time.Now()
	var admitted, sdkStart time.Time
	var stages imagetiming.Stages
	var sourceHit bool
	defer func() {
		end := time.Now()
		if admitted.IsZero() {
			admitted = end
		}
		if sdkStart.IsZero() {
			sdkStart = end
		}
		id := r.Header.Get("X-Request-ID")
		if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
			id = ""
		}
		slog.Info("metatube_job", "request_id", id, "image", image, "status", out.status,
			"queue_ms", admitted.Sub(started).Milliseconds(), "validation_ms", sdkStart.Sub(admitted).Milliseconds(),
			"sdk_ms", end.Sub(sdkStart).Milliseconds(), "total_ms", end.Sub(started).Milliseconds(),
			"fetch_ms", stages.Fetch.Milliseconds(), "read_ms", stages.Read.Milliseconds(),
			"pixel_wait_ms", stages.PixelWait.Milliseconds(), "decode_ms", stages.Decode.Milliseconds(),
			"encode_ms", stages.Encode.Milliseconds(), "source_hit", sourceHit, "bytes", len(out.body))
		g.logMemory()
	}()
	if r.Context().Err() != nil {
		return errorResponse(504, "upstream request timed out")
	}
	// An all-provider search starts multiple upstream requests. Queue it
	// before taking a shared SDK slot so details and images can still run.
	if searchesAllProviders(r) {
		select {
		case g.searchSlots <- struct{}{}:
			defer func() { <-g.searchSlots }()
		case <-r.Context().Done():
			return errorResponse(504, "upstream request timed out")
		}
	}
	select {
	case g.slots <- struct{}{}:
		admitted = time.Now()
		defer func() { <-g.slots }()
	case <-r.Context().Done():
		return errorResponse(504, "upstream request timed out")
	}
	if r.Context().Err() != nil {
		return errorResponse(504, "upstream request timed out")
	}
	if image {
		ctx, release := g.budget.Scope(imagetiming.With(r.Context(), &stages))
		defer release()
		r = r.WithContext(ctx)
	}

	defer func() {
		if recover() != nil {
			out = errorResponse(500, "internal server error")
		}
	}()
	if image && g.validateImage != nil {
		if err := g.validateImage(r); err != nil {
			return errorResponse(400, "image URL must belong to the requested item")
		}
	}
	// Validate ownership before looking up a shared source. Preview
	// backdrops rarely have other crops, so only primary/thumb seed it.
	var source imageutil.Source
	var expires time.Time
	var sourceKey string
	if image && g.validateImage != nil && g.cache.capacity > 0 {
		source.URL = r.URL.Query().Get("url")
		if source.URL != "" {
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			sourceKey = "source\x00" + strings.Join(parts[3:], "/") + "\x00" + source.URL
			if cached, ok := g.cache.get(sourceKey); ok {
				expires = cached.expires
				source.Data, sourceHit = cached.body, true
			}
			if sourceHit || parts[2] != "backdrop" {
				r = r.WithContext(imageutil.WithSource(r.Context(), &source))
			}
		}
	}
	c := &capture{header: make(http.Header)}
	sdkStart = time.Now()
	g.next.ServeHTTP(c, r)
	if r.Context().Err() != nil {
		return errorResponse(504, "upstream request timed out")
	}
	if c.overflow {
		return errorResponse(502, "upstream response exceeds size limit")
	}
	if c.status == 0 {
		c.status = 200
	}
	if c.status >= 400 {
		message := http.StatusText(c.status)
		if c.status >= 500 {
			message = "upstream request failed"
		}
		return errorResponse(c.status, message)
	}
	if c.status != 200 {
		return errorResponse(502, "unexpected upstream response")
	}
	header := make(http.Header)
	header.Set("Cache-Control", "no-store")
	body := c.body.Bytes()
	if image {
		if !strings.HasPrefix(c.header.Get("Content-Type"), "image/webp") {
			return errorResponse(502, "invalid upstream image")
		}
		header.Set("Content-Type", "image/webp")
		if expires.IsZero() {
			expires = g.cache.now().Add(g.config.CacheTTL)
		}
		for _, k := range []string{"X-MetaTube-Image-Width", "X-MetaTube-Image-Height"} {
			if v := c.header.Get(k); v != "" {
				header.Set(k, v)
			}
		}
		sum := sha256.Sum256(body)
		if !sourceHit && len(source.Data) > 0 && len(source.Data) <= 2<<20 {
			g.cache.put(sourceKey, response{body: bytes.Clone(source.Data), expires: expires})
		}
		header.Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
	} else {
		var err error
		body, err = cleanJSON(body, g.excluded)
		if err != nil {
			return errorResponse(502, "invalid upstream JSON")
		}
		header.Set("Content-Type", "application/json; charset=utf-8")
	}
	return response{status: 200, header: header, body: body, expires: expires}
}
func jsonResponse(data any) response {
	b, _ := json.Marshal(map[string]any{"data": data})
	return response{status: 200, header: http.Header{"Content-Type": []string{"application/json; charset=utf-8"}, "Cache-Control": []string{"no-store"}}, body: b}
}
func writeResponse(w http.ResponseWriter, r *http.Request, v response) {
	for k, values := range v.header {
		w.Header()[k] = append([]string(nil), values...)
	}
	if !v.expires.IsZero() {
		remaining := max(0, int(time.Until(v.expires).Seconds()))
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, s-maxage=%d", min(remaining, 3600), remaining))
	}
	if etag := v.header.Get("ETag"); etag != "" && v.status == 200 {
		for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
				w.WriteHeader(304)
				return
			}
		}
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(v.body)))
	w.WriteHeader(v.status)
	if r.Method != "HEAD" {
		_, _ = w.Write(v.body)
	}
}
