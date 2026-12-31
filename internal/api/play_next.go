package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/antresol-app/antresol-addon-online/internal/online"
)

// A play the app makes by itself (a tap on an episode, «Продолжить») names the
// sources that may take the place of its own (playRequest.Auto, Next). One
// source may need five seconds to say yes or no, so the others are asked at
// once, not in turn: when the first one fails, was refused lately, or is slow.

const (
	// maxNext: how many others are asked at once (a profile has callsPerUser
	// Lampac calls, the check of a substitute needs one).
	maxNext = 3
	// nextAfter is how long the first source is waited for alone.
	nextAfter = 6 * time.Second
	// nextGrace: a better source than the first to answer may still win.
	nextGrace = time.Second
)

// ready is a stream that may be opened, and the ref it is of.
type ready struct {
	ref string
	res online.Resolved
}

// resolved is the stream of in.Ref, checked; of an Auto request, that of the
// first of its refs that gives one.
func (a *API) resolved(ctx context.Context, u online.User, in playRequest) (ready, error) {
	one := func(ctx context.Context, ref string) (ready, error) {
		res, err := a.d.Online.Resolve(ctx, u, ref, in.Quality, in.Refresh)
		if err == nil {
			err = a.d.Online.CheckMedia(ctx, res)
		}
		return ready{ref, res}, err
	}
	if !in.Auto {
		return one(ctx, in.Ref)
	}
	first, rest, err := a.autoRefs(in)
	if err != nil {
		return ready{}, err
	}
	refs := append([]string{in.Ref}, rest...)
	type answer struct {
		i   int
		r   ready
		err error
	}
	answers := make(chan answer, len(refs))
	// not ended with the request: Lampac would be taken for unreachable, and
	// the next tap knows what they answered
	bg := context.WithoutCancel(ctx)
	ask := func(i int) {
		a.nextWG.Add(1)
		go func() {
			defer a.nextWG.Done()
			r, err := one(bg, refs[i])
			answers <- answer{i, r, err}
		}()
	}
	asked := 0
	askRest := func() {
		for i := 1; i < len(refs); i++ {
			ask(i)
			asked++
		}
	}
	failure := error(online.ErrSourceFailed)
	settled := make([]bool, len(refs))
	var slow <-chan time.Time
	restAsked := !first
	if first {
		ask(0)
		asked++
		t := time.NewTimer(nextAfter)
		defer t.Stop()
		slow = t.C
	} else {
		settled[0] = true
		askRest()
	}
	best := -1
	var won ready
	var grace <-chan time.Time
	for asked > 0 {
		select {
		case got := <-answers:
			asked--
			settled[got.i] = true
			switch {
			case got.err == nil:
				if best < 0 || got.i < best {
					best, won = got.i, got.r
				}
				if grace == nil {
					t := time.NewTimer(nextGrace)
					defer t.Stop()
					grace = t.C
				}
			case got.i == 0:
				failure = got.err
				if !sourceErr(got.err) {
					return ready{}, got.err // the others would say the same
				}
				if !restAsked && best < 0 {
					restAsked = true
					askRest()
				}
			}
			if best >= 0 && !slices.Contains(settled[:best], false) {
				return won, nil
			}
		case <-slow:
			slow = nil
			if !restAsked {
				restAsked = true
				askRest()
			}
		case <-grace:
			return won, nil
		case <-ctx.Done():
			return ready{}, ctx.Err()
		}
	}
	if best >= 0 {
		return won, nil
	}
	return ready{}, failure
}

// autoRefs are the refs an Auto request may play: whether its own is to be
// asked (not when its source refused the title lately), and the others: of the
// same film or episode, each of another source that did not refuse.
func (a *API) autoRefs(in playRequest) (first bool, rest []string, err error) {
	svc := a.d.Online
	_, rc, err := svc.Refs.Open(in.Ref)
	if err != nil {
		return false, nil, online.ErrBadRef
	}
	seen := []string{rc.Source}
	for _, ref := range in.Next {
		_, c, err := svc.Refs.Open(ref)
		if err != nil || c.Kind != rc.Kind || c.TMDBID != rc.TMDBID || c.Season != rc.Season || c.Episode != rc.Episode ||
			slices.Contains(seen, c.Source) || svc.Refused(c.Kind, c.TMDBID, c.Source) {
			continue
		}
		seen = append(seen, c.Source)
		if rest = append(rest, ref); len(rest) == maxNext {
			break
		}
	}
	return !svc.Refused(rc.Kind, rc.TMDBID, rc.Source), rest, nil
}

// sourceErr: the error is of the one source, another may play.
func sourceErr(err error) bool {
	for _, e := range []error{online.ErrSourceFailed, online.ErrNothing, online.ErrUnsupported, online.ErrBadRef} {
		if errors.Is(err, e) {
			return !errors.Is(err, online.ErrAuth)
		}
	}
	return false
}
