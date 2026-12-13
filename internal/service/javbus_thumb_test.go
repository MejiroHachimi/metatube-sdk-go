package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/metatube-community/metatube-sdk-go/provider/javbus"
)

func TestJavBusActorReferencesFromMovieOnly(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><body>
			<div class="star-name"><a title="First" href="/ja/star/abc?tab=all"></a></div>
			<div class="star-name"><a title="No link"></a></div>
			<div class="star-name"><a title="Other site" href="https://other.example/star/abc"></a></div>
			<div class="star-name"><a title="Second" href="/star/B2/"></a></div>
			<div class="star-name"><a title="Third" href="/ja/uncensored/star/abc"></a></div>
			<div class="star-name"><a title="Not a person" href="/ja/genre/abc"></a></div>
		</body></html>`)
	}))
	defer s.Close()
	m, err := javbus.New().GetMovieInfoByURL(s.URL + "/TEST-001")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || len(m.Actors) != 6 || len(m.ActorRefs) != 3 || m.ActorRefs[0].ID != "abc" || m.ActorRefs[1].Name != "Second" || m.ActorRefs[1].ID != "B2" || m.ActorRefs[2].ID != "uncensored:abc" {
		t.Fatalf("unexpected actor references: %+v in %d requests", m.ActorRefs, calls.Load())
	}
}

func TestJavBusThumbnailStopsAtFirstSuccess(t *testing.T) {
	var heads atomic.Int32
	var plural atomic.Bool
	var failure atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			heads.Add(1)
			if status := failure.Load(); status != 0 {
				w.WriteHeader(int(status))
				return
			}
			if strings.HasPrefix(r.URL.Path, "/thumbs/") != plural.Load() {
				w.WriteHeader(404)
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<html><body><a class="bigImage"><img src="/cover/%s_b.jpg" title="Example"></a></body></html>`, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer s.Close()
	bus := javbus.New()
	for i, want := range []int32{1, 2, 1, 2, 1} {
		heads.Store(0)
		plural.Store(i == 1 || i == 2)
		id := fmt.Sprintf("test%d", i)
		m, err := bus.GetMovieInfoByURL(s.URL + "/" + id)
		if err != nil {
			t.Fatal(err)
		}
		prefix := "/thumb/"
		if plural.Load() {
			prefix = "/thumbs/"
		}
		if m.ThumbURL != s.URL+prefix+id+".jpg" || heads.Load() != want {
			t.Fatalf("lookup %d: %d HEADs, thumbnail %q", i, heads.Load(), m.ThumbURL)
		}
	}
	for _, status := range []int32{403, 429, 500, 504} {
		heads.Store(0)
		failure.Store(status)
		m, err := bus.GetMovieInfoByURL(s.URL + "/failure")
		if err != nil || m.ThumbURL != "" || heads.Load() != 1 {
			t.Fatalf("unexpected retry on %d", status)
		}
	}
}
