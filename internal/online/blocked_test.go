package online

import (
	"errors"
	"testing"
)

func TestBlockedVoiceIsNotAVoice(t *testing.T) {
	rc := RefContext{Kind: "movie", TMDBID: 27205, Source: "alpha"}
	const blocked = `{"method":"play","url":"https://cdn.example/x.mp4","translate":"Заблокировано правообладателем!"}`
	if _, err := parseLevel([]byte(`{"type":"movie","data":[`+blocked+`]}`), rc); !errors.Is(err, ErrNothing) {
		t.Fatalf("only the notice: %v", err)
	}
	lv, err := parseLevel([]byte(`{"type":"movie","data":[`+blocked+`,{"method":"play","url":"https://cdn.example/y.mp4","translate":"Дубляж"}]}`), rc)
	if err != nil || len(lv.Files) != 1 || len(lv.play) != 1 || len(lv.ids) != 1 || lv.Files[0].Voice != "Дубляж" {
		t.Fatalf("%+v %v", lv, err)
	}

	rc.Kind = "series"
	eps := `"data":[{"method":"play","url":"https://cdn.example/1.mp4","s":1,"e":1,"name":"1 серия"}]`
	tab := `{"name":"Заблокировано правообладателем!","active":true,"url":"/lite/a?t=0"}`
	if _, err := parseLevel([]byte(`{"type":"episode","voice":[`+tab+`],`+eps+`}`), rc); !errors.Is(err, ErrNothing) {
		t.Fatalf("a blocked series: %v", err)
	}
	lv, err = parseLevel([]byte(`{"type":"episode","voice":[`+tab+`,{"name":"Amedia","active":false,"url":"/lite/a?t=1"}],`+eps+`}`), rc)
	if err != nil || len(lv.Voices) != 1 || lv.Voices[0].Name != "Amedia" || !lv.Episodes[0].Unsupported {
		t.Fatalf("%+v %v", lv, err)
	}
}

func TestPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"Pid<s>T</s>or":     "PidTor",
		" Tom &amp; Jerry ": "Tom & Jerry",
		"Tom & Jerry":       "Tom & Jerry",
		"5 < 6 > 4":         "5 < 6 > 4",
		"I <3 you":          "I <3 you",
	} {
		if got := plainText(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
