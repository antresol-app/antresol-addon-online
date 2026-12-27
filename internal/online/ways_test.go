package online

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Offers leave one of a profile's Lampac slots free, over however many titles
// are being looked up: what the person clicks meanwhile has it.
func TestWayOffers_LeaveTheViewerASlot(t *testing.T) {
	var now, most atomic.Int32
	release := make(chan struct{})
	s := fakeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/externalids":
			w.Write([]byte(`{}`))
		case r.URL.Path == "/lite/events":
			id := r.URL.Query().Get("id")
			fmt.Fprintf(w, `[{"name":"s","url":"http://lampac.test:9118/lite/s%s","show":true,"balanser":"s%s"}]`, id, id)
		case strings.HasPrefix(r.URL.Path, "/lite/s"):
			if r.URL.Path != "/lite/s9" { // what offers ask hangs
				n := now.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				<-release
				now.Add(-1)
			}
			w.Write([]byte(`{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"http://cdn.example/a.m3u8"}]}`))
		default:
			http.NotFound(w, r)
		}
	}), dune)
	u := adult()
	clicked, err := s.Sources(context.Background(), u, "movie", 9)
	if err != nil || len(clicked) != 1 {
		t.Fatal(clicked, err)
	}
	for id := 1; id <= callsPerUser+1; id++ {
		if offers, more := s.WayOffers(context.Background(), u, WayQuery{Kind: "movie", TMDBID: id}, 100*time.Millisecond); !more || len(offers) != 0 {
			t.Fatal(offers, more)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Browse(ctx, u, clicked[0].Ref); err != nil {
		t.Errorf("the viewer's own call: %v", err)
	}
	if n := most.Load(); n != waySlotsPerUser {
		t.Errorf("%d offers calls at once", n)
	}
	close(release)
	s.WaitOffers()
}

// waysOf is a service whose title has the sources slow and fast; slow answers
// once release is closed.
func waysOf(t *testing.T, release chan struct{}) *Service {
	return fakeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/externalids":
			w.Write([]byte(`{}`))
		case "/lite/events":
			w.Write([]byte(`[{"name":"slow","url":"http://lampac.test:9118/lite/slow","show":true,"balanser":"slow"},{"name":"fast","url":"http://lampac.test:9118/lite/fast","show":true,"balanser":"fast"}]`))
		case "/lite/slow", "/lite/fast":
			if r.URL.Path == "/lite/slow" {
				<-release
			}
			w.Write([]byte(`{"type":"movie","data":[{"method":"play","translate":"Дубляж","url":"http://cdn.example/a.m3u8"}]}`))
		default:
			http.NotFound(w, r)
		}
	}), dune)
}

// A source that does not answer holds up none of the others.
func TestWayOffers_SlowSourceHoldsUpNone(t *testing.T) {
	release := make(chan struct{})
	s := waysOf(t, release)
	q := WayQuery{Kind: "movie", TMDBID: 1}
	deadline := time.Now().Add(2 * time.Second)
	for {
		offers, more := s.WayOffers(context.Background(), adult(), q, 50*time.Millisecond)
		if len(offers) == 1 && offers[0].Note == "fast" && more {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(offers, more)
		}
	}
	close(release)
	s.WaitOffers()
	// the sources' own order stands, whichever answered first
	if offers, more := s.WayOffers(context.Background(), adult(), q, time.Second); more || len(offers) != 2 || offers[0].Note != "slow" {
		t.Error(offers, more)
	}
}

// The remembered source is asked before the rest.
func TestWayOffers_RememberedSourceFirst(t *testing.T) {
	release := make(chan struct{})
	s := waysOf(t, release)
	q := WayQuery{Kind: "movie", TMDBID: 1, Source: "slow"}
	if offers, more := s.WayOffers(context.Background(), adult(), q, 300*time.Millisecond); len(offers) != 0 || !more {
		t.Error("another source came first:", offers, more)
	}
	close(release)
	s.WaitOffers()
	if offers, more := s.WayOffers(context.Background(), adult(), q, time.Second); more || len(offers) != 2 || offers[0].Note != "slow" {
		t.Error(offers, more)
	}
}
