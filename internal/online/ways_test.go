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

// Offers ask Lampac one call at a time for a profile, over however many titles
// are being looked up: what the person clicks meanwhile has the other slot.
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
			if r.URL.Path != "/lite/s3" { // what offers ask hangs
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
	clicked, err := s.Sources(context.Background(), u, "movie", 3)
	if err != nil || len(clicked) != 1 {
		t.Fatal(clicked, err)
	}
	for id := 1; id <= 2; id++ {
		if offers, more := s.WayOffers(context.Background(), u, WayQuery{Kind: "movie", TMDBID: id}, 100*time.Millisecond); !more || len(offers) != 0 {
			t.Fatal(offers, more)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Browse(ctx, u, clicked[0].Ref); err != nil {
		t.Errorf("the viewer's own call: %v", err)
	}
	if n := most.Load(); n != 1 {
		t.Errorf("%d offers calls at once", n)
	}
	close(release)
	s.WaitOffers()
}
