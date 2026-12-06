package online

import (
	"encoding/base64"
	"encoding/json"
)

// The play-ref: the one transport format of a file or episode the addon
// plays, in the app protocol's rows (x/app/step), x/app/run's play.ref and
// the web player's send-to-TV ref, and what family.adopt takes from a TV.
// It wraps a signed ref of Refs (R) with what a play remembers.

// What a ref leads to.
const (
	RefBrowse = "b" // a level of a source (the source, a voice, a season, a candidate): the next step browses it
	RefFile   = "f" // a file or episode with several qualities: the next step asks the quality
	RefPlay   = "p" // a file or episode (and quality) to play: the run's
)

const (
	// MaxPlayRef bounds an encoded ref (the signed refs it wraps are at
	// most 8 KiB).
	MaxPlayRef = 16 << 10
	// MaxQualityName bounds a quality's name in a ref or a run.
	MaxQualityName = 100
	// maxRefQualities bounds the qualities a file's ref lists.
	maxRefQualities = 20
)

// PlayRef is a row's or a play's ref. R is the signed ref of the level or
// the file (Refs.Open reads it); the rest is what a play remembers: the
// quality asked (Q), the file's qualities (Qs, RefFile), the episode the
// source lists after this one (NS, NE) or that it lists none (L).
type PlayRef struct {
	K  string   `json:"k"`
	R  string   `json:"r"`
	Q  string   `json:"q,omitempty"`
	Qs []string `json:"qs,omitempty"`
	NS int      `json:"ns,omitempty"`
	NE int      `json:"ne,omitempty"`
	L  bool     `json:"l,omitempty"`
}

// Encode is the ref as the clients carry it (base64url of its JSON).
func (r PlayRef) Encode() string {
	b, _ := json.Marshal(r)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParsePlayRef reads an encoded ref; ErrBadRef when s is none of ours (it
// does not check R: Refs.Open does).
func ParsePlayRef(s string) (PlayRef, error) {
	if s == "" || len(s) > MaxPlayRef {
		return PlayRef{}, ErrBadRef
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return PlayRef{}, ErrBadRef
	}
	var ref PlayRef
	if json.Unmarshal(b, &ref) != nil || ref.R == "" || len(ref.Q) > MaxQualityName || len(ref.Qs) > maxRefQualities || ref.NS < 0 || ref.NE < 0 {
		return PlayRef{}, ErrBadRef
	}
	switch ref.K {
	case RefBrowse, RefFile, RefPlay:
	default:
		return PlayRef{}, ErrBadRef
	}
	for _, q := range ref.Qs {
		if len(q) > MaxQualityName {
			return PlayRef{}, ErrBadRef
		}
	}
	return ref, nil
}
