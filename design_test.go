package main

// The addon's pages run inside the app and take their look from its design
// tokens (web/DESIGN.md of the core, rule 1): no literal colour, type, radius,
// weight, layer, duration, spacing or control size in a module stylesheet, and
// no literal colour in the sources. A literal that has to stay says why, in a
// comment: `/* ds-allow: why */` after the declaration or as the first thing of
// its rule, `// ds-allow: why` on the line of the source or the one above.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	dsColour = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}\b|\b(?:rgba?|hsla?)\(`)
	dsNamed  = regexp.MustCompile(`(?i)(?:^|[\s,(])(white|black|red|green|blue|gray|grey|orange|yellow)(?:$|[\s,)])`)
	dsVar    = regexp.MustCompile(`var\([^()]*\)|url\([^)]*\)`)
	dsLength = regexp.MustCompile(`(-?\d*\.?\d+)(px|rem|em)\b`)
	dsPixels = regexp.MustCompile(`(-?\d*\.?\d+)px\b`)
	dsTime   = regexp.MustCompile(`(-?\d*\.?\d+)m?s\b`)
	dsInt    = regexp.MustCompile(`^-?\d+$`)
	dsWeight = regexp.MustCompile(`^(\d{3}|bold|bolder)$`)
	dsSpace  = regexp.MustCompile(`^(?:(?:padding|margin)(?:-(?:top|right|bottom|left|block|inline)(?:-(?:start|end))?)?|(?:row-|column-)?gap|top|right|bottom|left|inset(?:-(?:block|inline)(?:-(?:start|end))?)?)$`)
	dsSize   = regexp.MustCompile(`^(?:min-|max-)?(?:height|width)$`)
	dsTSX    = regexp.MustCompile(`(?i)['"` + "`" + `][^'"` + "`" + `]*(?:#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})\b|\b(?:rgba?|hsla?)\()|\b(?:color|fill|stroke|background)\s*[=:]\s*\{?\s*['"](?:white|black)['"]`)
)

// the heights and widths of the token scale and the off-grid ones beside it
var dsControls = map[string]bool{"30px": true, "32px": true, "36px": true, "40px": true, "44px": true, "46px": true, "48px": true, "52px": true}

func dsOver(re *regexp.Regexp, v string, limit float64) bool {
	for _, m := range re.FindAllStringSubmatch(v, -1) {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && (n > limit || n < -limit) {
			return true
		}
	}
	return false
}

// dsBreaks names the rule a declaration breaks, or "".
func dsBreaks(prop, value string) string {
	bare := value
	for prev := ""; prev != bare; {
		prev, bare = bare, dsVar.ReplaceAllString(bare, "")
	}
	shadow := prop == "box-shadow" || prop == "text-shadow"
	colourProp := shadow || strings.Contains(prop, "color") || strings.HasPrefix(prop, "background") ||
		strings.HasPrefix(prop, "border") || prop == "outline" || prop == "fill" || prop == "stroke"
	switch {
	case dsColour.MatchString(bare) || colourProp && dsNamed.MatchString(bare):
		return "colour"
	case (prop == "font" || prop == "font-size") && dsOver(dsLength, strings.ReplaceAll(bare, "em", "rem"), 0):
		return "type"
	case strings.HasSuffix(prop, "radius") && dsOver(dsLength, bare, 0) && !strings.Contains(value, "999"):
		return "radius"
	case prop == "font-weight" && dsWeight.MatchString(value):
		return "weight"
	case prop == "z-index" && dsInt.MatchString(value) && value != "0":
		return "zindex"
	case (strings.HasPrefix(prop, "transition") || strings.HasPrefix(prop, "animation")) && dsOver(dsTime, bare, 0):
		return "motion"
	case dsSpace.MatchString(prop) && dsOver(dsPixels, bare, 2):
		return "space"
	case dsSize.MatchString(prop) && dsControls[value]:
		return "control size"
	}
	return ""
}

type dsFinding struct {
	line       int
	rule, text string
}

// dsCSS reads a stylesheet declaration by declaration.
func dsCSS(css string) []dsFinding {
	var out []dsFinding
	var buf strings.Builder
	var allowed []bool // per open rule: its first thing was a ds-allow comment
	line, start, fresh, excused := 1, 1, false, false
	last := -1        // the finding of the declaration that just ended
	lastLine := 0     // and the line it ended on
	flush := func() { // the declaration in buf has ended
		decl := strings.TrimSpace(buf.String())
		buf.Reset()
		prop, value, ok := strings.Cut(decl, ":")
		last, lastLine = -1, line
		skip := excused || len(allowed) > 0 && allowed[len(allowed)-1]
		excused = false
		if !ok || len(allowed) == 0 || skip {
			return
		}
		prop, value = strings.TrimSpace(prop), strings.TrimSpace(value)
		if rule := dsBreaks(prop, value); rule != "" {
			out = append(out, dsFinding{start, rule, decl})
			last = len(out) - 1
		}
	}
	for i := 0; i < len(css); i++ {
		switch c := css[i]; {
		case c == '/' && i+1 < len(css) && css[i+1] == '*':
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return out
			}
			text := css[i+2 : i+2+end]
			if strings.HasPrefix(strings.TrimSpace(text), "ds-allow:") {
				switch {
				case strings.TrimSpace(buf.String()) != "":
					excused = true // inside the declaration
				case fresh:
					allowed[len(allowed)-1] = true
				case lastLine == line && last >= 0:
					out, last = out[:last], -1 // trailing the declaration
				}
			}
			fresh = false
			line += strings.Count(text, "\n")
			i += end + 3
		case c == '{':
			// what came before is a selector or an at-rule, not a declaration
			buf.Reset()
			inherited := len(allowed) > 0 && allowed[len(allowed)-1]
			allowed, fresh = append(allowed, inherited), true
		case c == ';':
			fresh = false
			flush()
		case c == '}':
			flush()
			fresh = false
			if len(allowed) > 0 {
				allowed = allowed[:len(allowed)-1]
			}
		default:
			if c == '\n' {
				line++
			}
			if strings.TrimSpace(buf.String()) == "" {
				buf.Reset()
				start = line
			}
			buf.WriteByte(c)
		}
	}
	return out
}

// dsSource finds literal colours in a TypeScript source.
func dsSource(src string) []dsFinding {
	var out []dsFinding
	prev := ""
	for i, l := range strings.Split(src, "\n") {
		t := strings.TrimSpace(l)
		comment := strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*")
		if !comment && dsTSX.MatchString(l) && !strings.Contains(l, "ds-allow:") && !strings.Contains(prev, "ds-allow:") {
			out = append(out, dsFinding{i + 1, "colour", t})
		}
		prev = l
	}
	return out
}

func TestDesignTokens(t *testing.T) {
	sheets := 0
	err := filepath.WalkDir(filepath.Join("web", "src"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "__tests__" || d.Name() == "test" {
				return filepath.SkipDir
			}
			return nil
		}
		var check func(string) []dsFinding
		switch filepath.Ext(p) {
		case ".css":
			check = dsCSS
			sheets++
		case ".ts", ".tsx":
			check = dsSource
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, f := range check(string(b)) {
			t.Errorf("%s:%d: a literal %s, use a token (or say why: ds-allow): %s", filepath.ToSlash(p), f.line, f.rule, f.text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if sheets == 0 {
		t.Fatal("no stylesheets under web/src")
	}
}

func TestDesignTokensFinds(t *testing.T) {
	rules := func(found []dsFinding) string {
		var s []string
		for _, f := range found {
			s = append(s, f.rule)
		}
		return strings.Join(s, ",")
	}
	for css, want := range map[string]string{
		".a { color: #fff; border: 1px solid rgba(0,0,0,.5) }":                "colour,colour",
		".a { background: white; color: var(--label, #fff) }":                 "colour",
		".a { white-space: nowrap; color: var(--white) }":                     "",
		".a { font: 600 13px / 1.2 var(--font-text); border-radius: 6px }":    "type,radius",
		".a { font-weight: 600; z-index: 3; transition: opacity 160ms ease }": "weight,zindex,motion",
		".a { padding: 0 14px; margin: 1px; height: 44px; width: 120px }":     "space,control size",
		"@media (max-width: 699px) { .a { gap: 8px } }":                       "space",
		".a { top: 50%; right: 8px; bottom: -1px; inset: 6px 0 }":             "space,space",
		".a { color: #fff; /* ds-allow: art */\n background: #000 }":          "colour",
		".a { color: #fff /* ds-allow: art */ }":                              "",
		".a { /* ds-allow: a poster */ color: #fff; background: #000 }":       "",
		"/* a note */\n.a:hover { border-radius: var(--r-md) 0 0 50% }":       "",
	} {
		if got := rules(dsCSS(css)); got != want {
			t.Errorf("%q: %q, want %q", css, got, want)
		}
	}
	for src, want := range map[string]string{
		`const c = '#1c1c1e'`:                   "colour",
		`<path fill="white" />`:                 "colour",
		`style={{ color: 'rgba(0,0,0,.5)' }}`:   "colour",
		`<a href="#top">`:                       "",
		"// ds-allow: a logo\nconst c = '#fff'": "",
		`// the colour #fff`:                    "",
	} {
		if got := rules(dsSource(src)); got != want {
			t.Errorf("%q: %q, want %q", src, got, want)
		}
	}
}
