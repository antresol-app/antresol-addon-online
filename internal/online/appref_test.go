package online

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// The play-ref is the one format of the rows, x/app/run's play.ref, the web
// player's ref for a TV and family.adopt's: its wire form is fixed.
func TestPlayRefCodec(t *testing.T) {
	good := PlayRef{K: RefFile, R: "x.y", Qs: []string{"1080p", "720p"}, NS: 1, NE: 2, L: true}
	got, err := ParsePlayRef(good.Encode())
	if err != nil || got.K != RefFile || got.R != "x.y" || len(got.Qs) != 2 || got.NS != 1 || got.NE != 2 || !got.L {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	// the wire form: base64url of the JSON with short keys, empty ones left out
	raw, _ := base64.RawURLEncoding.DecodeString(PlayRef{K: RefPlay, R: "a.b", Q: "720p"}.Encode())
	if string(raw) != `{"k":"p","r":"a.b","q":"720p"}` {
		t.Fatalf("wire %s", raw)
	}
	raw, _ = base64.RawURLEncoding.DecodeString(good.Encode())
	if string(raw) != `{"k":"f","r":"x.y","qs":["1080p","720p"],"ns":1,"ne":2,"l":true}` {
		t.Fatalf("wire %s", raw)
	}
	for name, ref := range map[string]string{
		"none":           "",
		"not base64":     "!!",
		"not JSON":       "bm9wZQ",
		"a signed ref":   "eyJwIjoiL2xpdGUvYSJ9.abc",
		"no ref":         PlayRef{K: RefPlay}.Encode(),
		"unknown kind":   PlayRef{K: "x", R: "r"}.Encode(),
		"long quality":   PlayRef{K: RefPlay, R: "r", Q: strings.Repeat("q", MaxQualityName+1)}.Encode(),
		"many qualities": PlayRef{K: RefFile, R: "r", Qs: make([]string, 21)}.Encode(),
		"long one":       PlayRef{K: RefFile, R: "r", Qs: []string{strings.Repeat("q", MaxQualityName+1)}}.Encode(),
		"negative":       PlayRef{K: RefPlay, R: "r", NS: -1}.Encode(),
		"huge":           strings.Repeat("A", MaxPlayRef+1),
	} {
		if got, err := ParsePlayRef(ref); !errors.Is(err, ErrBadRef) {
			t.Errorf("%s accepted: %+v %v", name, got, err)
		}
	}
}
