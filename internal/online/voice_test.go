package online

import "testing"

// A voice-over's name says its language only when it does.
func TestReadVoice(t *testing.T) {
	for name, want := range map[string]voiceInfo{
		"Дубляж":                 {Lang: "ru", Dub: "dub"},
		"Дублированный":          {Lang: "ru", Dub: "dub"},
		"Многоголосый":           {Lang: "ru", Dub: "multi"},
		"Двухголосый закадровый": {Lang: "ru", Dub: "multi"},
		"Авторский (Гаврилов)":   {Lang: "ru", Dub: "single"},
		"Кубик в Кубе":           {Lang: "ru"},
		"NewWave":                {},
		"Red Studio":             {},
		"MVO":                    {Dub: "multi"},
		"Оригинал":               {Original: true},
		"Original (ENG)":         {Original: true, Lang: "en"},
		"Без перевода":           {Original: true},
		"Английский":             {Lang: "en"},
		"Немецкий дубляж":        {Lang: "de", Dub: "dub"},
		"Украинский дубляж":      {Lang: "uk", Dub: "dub"},
		"Дубльований":            {Lang: "uk", Dub: "dub"},
		"Багатоголосий":          {Lang: "uk", Dub: "multi"},
		"Дубляж (укр)":           {Lang: "uk", Dub: "dub"},
		"Студія «Проба»":         {Lang: "uk"},
		"Қазақша дубляж":         {Dub: "dub"},
		"Субтитры":               {},
		"По умолчанию":           {},
		"":                       {},
		"Полное дублирование (Studio X)": {Lang: "ru", Dub: "dub"},
	} {
		if got := readVoice(name); got != want {
			t.Errorf("%q: %+v, want %+v", name, got, want)
		}
	}
}

func TestReadQuality(t *testing.T) {
	for label, want := range map[string]picture{
		"1080p": {height: 1080}, "4K": {height: 2160}, "2160p HDR": {height: 2160, hdr: true}, "1080p Ultra": {height: 1080},
		"HD": {height: 720}, "SD": {}, "auto": {}, "": {},
	} {
		if got := readQuality(label); got != want {
			t.Errorf("%q: %+v, want %+v", label, got, want)
		}
	}
}
