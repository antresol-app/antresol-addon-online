package online

import (
	"strings"
	"unicode"
)

// voiceInfo is what a voice-over's name says of it; what it does not say is
// zero.
type voiceInfo struct {
	Lang     string // ISO 639-1
	Dub      string // addonkit.OfferDub | OfferMultiVoice | OfferSingleVoice
	Original bool
}

// languageWords are the beginnings of the words that name a language.
var languageWords = []struct{ prefix, lang string }{
	{"русск", "ru"}, {"английск", "en"}, {"english", "en"}, {"украин", "uk"}, {"україн", "uk"}, {"немецк", "de"},
	{"французск", "fr"}, {"испанск", "es"}, {"итальянск", "it"}, {"японск", "ja"}, {"корейск", "ko"}, {"китайск", "zh"},
	{"турецк", "tr"}, {"польск", "pl"}, {"казахск", "kk"}, {"белорусск", "be"}, {"грузинск", "ka"}, {"узбекск", "uz"},
	{"армянск", "hy"}, {"азербайджанск", "az"},
}

// languageCodes are words that are a language's code.
var languageCodes = map[string]string{"ru": "ru", "rus": "ru", "en": "en", "eng": "en", "ukr": "uk", "укр": "uk"}

// noLanguage are Cyrillic words of a name that says nothing of the language
// spoken: subtitles, a source's «default».
var noLanguage = []string{"субтитр", "умолчан", "стандарт", "неизвест"}

// readVoice reads a voice-over's name: its kind, whether it is the original
// sound, and the language when the name says it. A name in Russian (a dub, a
// studio) is a Russian voice-over, one marked Ukrainian a Ukrainian one; a
// Latin name alone (a studio's) says nothing.
func readVoice(name string) voiceInfo {
	var v voiceInfo
	lower := strings.ReplaceAll(strings.ToLower(name), "ё", "е")
	words := strings.FieldsFunc(lower, func(r rune) bool { return !unicode.IsLetter(r) })
	cyrillic, silent := false, false
	for _, w := range words {
		has := func(prefixes ...string) bool {
			for _, p := range prefixes {
				if strings.HasPrefix(w, p) {
					return true
				}
			}
			return false
		}
		switch {
		case has("original", "оригинал", "оригінал"):
			v.Original = true
			continue
		case has("дубляж", "дублир", "дубльов") || w == "dub" || w == "дб":
			v.Dub = "dub"
		case has("многоголос", "багатоголос", "двухголос", "двуголос", "двоголос") || w == "mvo" || w == "dvo":
			v.Dub = "multi"
		case has("одноголос", "авторск") || w == "avo":
			v.Dub = "single"
		}
		if v.Lang == "" {
			v.Lang = languageCodes[w]
		}
		for _, l := range languageWords {
			if strings.HasPrefix(w, l.prefix) {
				v.Lang = l.lang
			}
		}
		if strings.ContainsFunc(w, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) {
			cyrillic = true
		}
		silent = silent || has(noLanguage...)
	}
	if strings.Contains(lower, "без перевода") {
		v.Original = true
	}
	if v.Original {
		v.Dub = ""
		return v
	}
	if v.Lang != "" || !cyrillic || silent {
		return v
	}
	switch {
	// letters Russian does not have: Kazakh ones say nothing here, the
	// Ukrainian ones say Ukrainian
	case strings.ContainsAny(lower, "әғқңөұүһ"):
	case strings.ContainsAny(lower, "іїєґ") || hasWordPrefix(words, "багатоголос", "дубльов", "двоголос"):
		v.Lang = "uk"
	default:
		v.Lang = "ru"
	}
	return v
}

func hasWordPrefix(words []string, prefixes ...string) bool {
	for _, w := range words {
		for _, p := range prefixes {
			if strings.HasPrefix(w, p) {
				return true
			}
		}
	}
	return false
}
