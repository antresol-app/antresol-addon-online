package online

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// Changed settings of the sources: a title's list is asked anew, one asked
// before the change is not kept, and the marks go, here and as saved.
func TestSetupChanged(t *testing.T) {
	ctx := context.Background()
	var beta atomic.Bool // the new account is in force
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	s := fakeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/externalids":
			w.Write([]byte(`{}`))
		case "/lite/events":
			out := `[{"name":"alpha","url":"http://lampac.test:9118/lite/alpha","show":true,"balanser":"alpha"}`
			if beta.Load() {
				out += `,{"name":"beta","url":"http://lampac.test:9118/lite/beta","show":true,"balanser":"beta"}`
			} else if r.URL.Query().Get("id") == "2" {
				asked <- struct{}{}
				<-answer
			}
			fmt.Fprint(w, out+"]")
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}), dune)
	rch := &fakeRchStore{saved: make(chan struct{}, 4)}
	rch.attach(s)
	saved := make(chan int, 4)
	s.SaveRefused = func(_ context.Context, m []RefusedMark) error { saved <- len(m); return nil }
	list := func(id int) []string {
		t.Helper()
		srcs, err := s.Sources(ctx, adult(), "movie", id)
		if err != nil {
			t.Fatal(err)
		}
		return ids(srcs)
	}
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal(what)
		}
	}

	if got := list(1); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("before: %v", got)
	}
	s.noteRch("beta", errNeedsClient)
	wait("the rch mark is not saved", rch.saved)
	s.noteRefused(RefContext{Kind: "movie", TMDBID: 1, Source: "beta"})
	if n := <-saved; n != 1 {
		t.Fatalf("saved %d refusals", n)
	}
	old := make(chan struct{})
	go func() { defer close(old); s.Sources(ctx, adult(), "movie", 2) }()
	wait("the list of title 2 is not asked", asked)

	beta.Store(true)
	s.SetupChanged()
	wait("the rch marks are not saved", rch.saved)
	if n := <-saved; n != 0 || len(rch.marks) != 0 {
		t.Fatalf("saved marks: %d %v", n, rch.marks)
	}
	close(answer)
	wait("the old list does not end", old)
	for _, id := range []int{1, 2} {
		if got := list(id); !slices.Equal(got, []string{"alpha", "beta"}) {
			t.Errorf("title %d after the change: %v", id, got)
		}
	}
	if s.isRefused(offerKey{"movie", 1, "beta"}) {
		t.Error("still refused")
	}
}
