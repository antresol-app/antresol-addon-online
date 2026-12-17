package online

import (
	"strings"

	"github.com/antresol-app/antresol-addon-online/internal/corecopy/subtitles"
)

// ruLangWords are the Russian plural forms sources label their subtitles
// with, which the core's tag table does not list («Русские» it does).
var ruLangWords = map[string]string{
	"английские": "en", "украинские": "uk", "немецкие": "de", "французские": "fr", "испанские": "es",
	"итальянские": "it", "японские": "ja", "китайские": "zh", "корейские": "ko", "польские": "pl", "португальские": "pt",
}

// wordLang is the language a tag or a name in a label stands for, else "".
func wordLang(w string) string {
	if l := subtitles.NormLang(w); l != "" {
		return l
	}
	return ruLangWords[strings.ToLower(strings.TrimSpace(w))]
}

// subtitleWords say «subtitles» in a label, which says nothing of the track.
var subtitleWords = map[string]bool{"субтитры": true, "субтитр": true, "subtitles": true, "subtitle": true, "subs": true, "sub": true}

// SubExtra is what a source's subtitle label says beyond the language it
// names and the word «subtitles»: «Русские» says "", «English (SDH)» «SDH».
// The player names the track's language itself, in the interface language,
// so the label is sent as the track's title only for what it adds.
func SubExtra(label string) string {
	var rest []string
	for _, w := range labelWords(label) {
		if wordLang(w) != "" || subtitleWords[strings.ToLower(w)] {
			continue
		}
		rest = append(rest, w)
	}
	return strings.Join(rest, " ")
}
