package lampacconf

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tailscale/hujson"
)

func file(t *testing.T, text string) *File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "init.conf")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return &File{Path: p}
}

func text(t *testing.T, f *File) string {
	t.Helper()
	b, err := os.ReadFile(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func parsed(t *testing.T, s string) map[string]any {
	t.Helper()
	b, err := hujson.Standardize([]byte(s))
	if err != nil {
		t.Fatalf("%v in:\n%s", err, s)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func p(s string) *string { return &s }

const own = `{
  // my server
  "listen": {"port": 9118}, // as it was
  "Alpha": {
    "enable": false, /* until I pay */
    "host": "https://alpha.example",
    "token": "old" // from the site
  },
  "accsdb": {"enable": true, "shared_passwd": "hidden"},
}
`

// What is not the page's stays to the byte: comments, order, other fields.
func TestKeepsTheRestOfTheFile(t *testing.T) {
	f := file(t, own)
	if err := f.SaveSource(SourceSave{Name: "alpha", Kind: KindToken, Secret: p("new"), Proxy: true}, nil); err != nil {
		t.Fatal(err)
	}
	got := text(t, f)
	for _, keep := range []string{"  // my server\n  \"listen\": {\"port\": 9118}, // as it was\n", "/* until I pay */", "// from the site",
		`"host": "https://alpha.example"`, `"accsdb": {"enable": true, "shared_passwd": "hidden"}`} {
		if !strings.Contains(got, keep) {
			t.Errorf("lost %q in:\n%s", keep, got)
		}
	}
	want := map[string]any{"enable": true, "host": "https://alpha.example", "token": "new", "useproxy": true}
	if a := parsed(t, got)["Alpha"]; !reflect.DeepEqual(a, want) {
		t.Errorf("Alpha = %v", a)
	}
	// taking it back out leaves what was the person's, and turns the source
	// over to Lampac's default
	if err := f.RemoveSource("Alpha"); err != nil {
		t.Fatal(err)
	}
	if a := parsed(t, text(t, f))["Alpha"]; !reflect.DeepEqual(a, map[string]any{"host": "https://alpha.example"}) {
		t.Errorf("after the removal: %v", a)
	}
}

// The comments around what is taken out stay: they are of the line above, or
// settings the person has commented out.
func TestKeepsTheCommentsAround(t *testing.T) {
	const start = `{
  "listen": {"port": 9118}, // port behind nginx
  // "Gamma": {"host": "https://mirror.example"},
  // keep this
  "Beta": {"token": "x"}%s
}
`
	const rest = `{
  "listen": {"port": 9118}%s // port behind nginx
  // "Gamma": {"host": "https://mirror.example"},
  // keep this%s
}
`
	for _, c := range []struct{ name, start, want string }{
		{"the last", fmt.Sprintf(start, ""), fmt.Sprintf(rest, "", "")},
		{"the last, a trailing comma", fmt.Sprintf(start, ","), fmt.Sprintf(rest, "", "")},
		{"in the middle", fmt.Sprintf(start, ", // mine\n  \"tmdb\": {}"), fmt.Sprintf(rest, ",", "\n // mine\n  \"tmdb\": {}")},
		{"the only one", "{\n  // own\n  \"Beta\": {\"token\": \"x\"}\n}", "{\n  // own\n}"},
		{"a block comment", `{"a": 1, /* own */ "Beta": {"token": "x"}, "b": 2}`, "{\"a\": 1, /* own */\n \"b\": 2}"},
		{"inside the section", "{\"Beta\": {\n  // \"host\": \"https://mirror.example\",\n  \"token\": \"x\"\n}}",
			"{\"Beta\": {\n  // \"host\": \"https://mirror.example\",\n}}"},
	} {
		f := file(t, c.start)
		if err := f.RemoveSource("Beta"); err != nil {
			t.Fatal(c.name, err)
		}
		if got := text(t, f); got != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", c.name, got, c.want)
		}
	}
	f := file(t, "{\n  \"proxy\": {\n    // \"list\": [\"http://192.0.2.9:1\"],\n    \"list\": [\"http://192.0.2.1:1\"]\n  }\n}")
	if err := f.SaveProxy(ProxySave{}); err != nil {
		t.Fatal(err)
	}
	if got := text(t, f); !strings.Contains(got, `// "list": ["http://192.0.2.9:1"],`) || strings.Contains(got, "192.0.2.1") {
		t.Errorf("the proxy: %s", got)
	}
}

func TestSourcesRoundTrip(t *testing.T) {
	for _, start := range []string{"{}", "", "{}\n", "\xef\xbb\xbf{}", "{\n}\n", `{"listen":{"port":1},}`} {
		f := file(t, start)
		if err := f.SaveSource(SourceSave{Name: "ALPHA", Kind: KindLogin, Login: "me", Secret: p(`p"\ж`)}, []string{"Alpha"}); err != nil {
			t.Fatalf("%q: %v", start, err)
		}
		if err := f.SaveSource(SourceSave{Name: "Beta", Proxy: true}, nil); err != nil {
			t.Fatal(err)
		}
		v, err := f.View()
		want := []Source{{Name: "Alpha", Kind: KindLogin, Login: "me", SecretSet: true}, {Name: "Beta", Proxy: true}}
		if err != nil || v.State != StateOK || !reflect.DeepEqual(v.Sources, want) {
			t.Fatalf("%q: %+v %v\n%s", start, v, err, text(t, f))
		}
		if a := parsed(t, strings.TrimPrefix(text(t, f), "\xef\xbb\xbf"))["Alpha"].(map[string]any); a["passwd"] != `p"\ж` || a["enable"] != true {
			t.Fatalf("written: %v", a)
		}
		// the secret stays when none is typed; another way in replaces it
		if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindLogin, Login: "me2"}, nil); err != nil {
			t.Fatal(err)
		}
		if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken}, nil); err == nil {
			t.Fatal("a token was taken without a value")
		}
		if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken, Secret: p("tok")}, nil); err != nil {
			t.Fatal(err)
		}
		if a := parsed(t, strings.TrimPrefix(text(t, f), "\xef\xbb\xbf"))["Alpha"]; !reflect.DeepEqual(a, map[string]any{"token": "tok", "enable": true}) {
			t.Fatalf("token: %v", a)
		}
		for _, n := range []string{"Alpha", "Beta", "Gone"} {
			if err := f.RemoveSource(n); err != nil {
				t.Fatal(err)
			}
		}
		if m := parsed(t, strings.TrimPrefix(text(t, f), "\xef\xbb\xbf")); m["Alpha"] != nil || m["Beta"] != nil {
			t.Fatalf("left: %v", m)
		}
	}
}

// A source the person turned off is not turned on by a change of its proxy.
func TestProxyAloneDoesNotTurnASourceOn(t *testing.T) {
	f := file(t, `{"Alpha": {"enable": false, "token": "x"}}`)
	if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken, Proxy: true}, nil); err != nil {
		t.Fatal(err)
	}
	if a := parsed(t, text(t, f))["Alpha"].(map[string]any); a["enable"] != false || a["useproxy"] != true {
		t.Fatal(a)
	}
}

// A removal takes out the "enable" that came with an account, never the
// person's own.
func TestRemoveAndEnable(t *testing.T) {
	for start, want := range map[string]map[string]any{
		`{"Alpha": {"enable": true, "token": "x"}}`:                  nil,
		`{"Alpha": {"enable": true, "login": "me", "host": "h"}}`:    {"host": "h"},
		`{"Alpha": {"enable": false, "token": "x"}}`:                 {"enable": false},
		`{"Alpha": {"enable": true, "useproxy": true}}`:              {"enable": true},
		`{"Alpha": {"enable": true, "useproxy": true, "host": "h"}}`: {"enable": true, "host": "h"},
	} {
		f := file(t, start)
		if err := f.RemoveSource("Alpha"); err != nil {
			t.Fatal(err)
		}
		got, _ := parsed(t, text(t, f))["Alpha"].(map[string]any)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v", start, got)
		}
	}
}

// A section with a token and a login written by hand keeps both until another
// way in is picked.
func TestBothWaysIn(t *testing.T) {
	f := file(t, `{"Alpha": {"enable": false, "token": "tok", "login": "me", "passwd": "pw"}}`)
	if v, err := f.View(); err != nil || len(v.Sources) != 1 || v.Sources[0].Kind != KindToken {
		t.Fatalf("%+v %v", v, err)
	}
	if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken, Proxy: true}, nil); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"enable": false, "token": "tok", "login": "me", "passwd": "pw", "useproxy": true}
	if a := parsed(t, text(t, f))["Alpha"]; !reflect.DeepEqual(a, want) {
		t.Fatalf("the proxy alone: %v", a)
	}
	if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindLogin, Login: "me"}, nil); err != nil {
		t.Fatal(err)
	}
	if a := parsed(t, text(t, f))["Alpha"]; !reflect.DeepEqual(a, map[string]any{"enable": false, "login": "me", "passwd": "pw"}) {
		t.Fatalf("the login picked: %v", a)
	}
}

func TestProxy(t *testing.T) {
	f := file(t, `{"proxy": {"BypassOnLocal": true, "list": ["socks5://me:s3@192.0.2.1:1080"]}}`)
	v, err := f.View()
	if err != nil || v.Proxy != (Proxy{URL: "socks5://192.0.2.1:1080", Username: "me", PasswordSet: true}) {
		t.Fatalf("%+v %v", v.Proxy, err)
	}
	if err := f.SaveProxy(ProxySave{URL: "socks5://192.0.2.2:1080", Username: "me"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"BypassOnLocal": true, "list": []any{"socks5://192.0.2.2:1080"}, "useAuth": true, "username": "me", "password": "s3"}
	if got := parsed(t, text(t, f))["proxy"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	if err := f.SaveProxy(ProxySave{}); err != nil {
		t.Fatal(err)
	}
	if got := parsed(t, text(t, f))["proxy"]; !reflect.DeepEqual(got, map[string]any{"BypassOnLocal": true}) {
		t.Fatalf("removed: %v", got)
	}
	for _, bad := range []string{"ftp://192.0.2.1:1", "192.0.2.1", "http://me:p@192.0.2.1:1", "http://192.0.2.1:1/x"} {
		if err := f.SaveProxy(ProxySave{URL: bad}); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	// a list of the person's own stays theirs
	many := `{"proxy": {"list": ["http://192.0.2.1:1", "http://192.0.2.2:1"]}}`
	f = file(t, many)
	if v, _ := f.View(); !v.Proxy.Manual || v.Proxy.URL != "" {
		t.Fatalf("%+v", v.Proxy)
	}
	if err := f.SaveProxy(ProxySave{}); err == nil || text(t, f) != many {
		t.Fatalf("changed: %v %s", err, text(t, f))
	}
}

// A file that cannot be used is left alone, and the page is told why.
func TestStates(t *testing.T) {
	dir := t.TempDir()
	missing := &File{Path: filepath.Join(dir, "init.conf")}
	folder := &File{Path: dir}
	broken := file(t, `{"Alpha": {"token": "s3cret" "x"}}`)
	bare := file(t, `"listen": {"port": 1}`)
	readonly := file(t, "{}")
	if err := os.Chmod(readonly.Path, 0o400); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		f    *File
		want string
	}{{missing, StateNone}, {folder, StateNone}, {broken, StateInvalid}, {bare, StateInvalid}, {readonly, StateReadonly}} {
		if c.want == StateReadonly && os.Geteuid() == 0 {
			continue
		}
		v, err := c.f.View()
		if err != nil || v.State != c.want {
			t.Errorf("%s: %q %v", c.want, v.State, err)
		}
		var refused *Error
		if err := c.f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken, Secret: p("x")}, nil); !errors.As(err, &refused) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: a save: %v", c.want, err)
		}
	}
	if _, err := os.Stat(missing.Path); err == nil {
		t.Error("the missing file was made: Lampac would not see it")
	}
	if text(t, broken) != `{"Alpha": {"token": "s3cret" "x"}}` {
		t.Error("the broken file was changed")
	}
}

// Lampac's container has the file itself mounted: it must stay the same file.
func TestSameFile(t *testing.T) {
	f := file(t, `{"Alpha": {"token": "`+strings.Repeat("x", 500)+`"}}`)
	before, err := os.Stat(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SaveSource(SourceSave{Name: "Alpha", Kind: KindToken, Secret: p("y")}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(f.Path)
	if err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Fatal("another file", err)
	}
	if got := text(t, f); got != `{"Alpha": {"token": "y",`+"\n    \"enable\": true}}" {
		t.Fatalf("%q", got)
	}
}

// fullDisk is a file that takes no more than room bytes, and fails after them.
type fullDisk struct {
	b    []byte
	room int
}

func (d *fullDisk) WriteAt(p []byte, off int64) (int, error) {
	n := min(len(p), d.room-int(off))
	d.b = append(d.b[:off], append(slices.Clone(p[:n]), d.b[min(len(d.b), int(off)+n):]...)...)
	if n < len(p) {
		return n, syscall.ENOSPC
	}
	return n, nil
}
func (d *fullDisk) Truncate(n int64) error { d.b = d.b[:n]; return nil }
func (d *fullDisk) Sync() error            { return nil }

// A write that fails half way leaves the file as it was, not half of each.
func TestFailedWritePutsTheOldBack(t *testing.T) {
	const old, next = `{"Alpha": {"token": "old"}}`, `{"Alpha": {"token": "new", "enable": true}}`
	d := &fullDisk{b: []byte(old), room: len(old) + 4}
	if err := rewrite(d, []byte(next), []byte(old)); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	if string(d.b) != old {
		t.Fatalf("left: %s", d.b)
	}
	d.room = 1000
	for _, b := range []string{next, old} { // longer, then shorter
		if err := rewrite(d, []byte(b), slices.Clone(d.b)); err != nil || string(d.b) != b {
			t.Fatalf("%v %s", err, d.b)
		}
	}
}

func TestNotSources(t *testing.T) {
	f := file(t, `{"tmdb": {"useproxy": true}, "Alpha": false, "Beta": {"host": "x"}}`)
	if v, err := f.View(); err != nil || len(v.Sources) != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	for _, n := range []string{"accsdb", "Listen", "a b", "", "Alpha"} {
		if err := f.SaveSource(SourceSave{Name: n, Kind: KindToken, Secret: p("x")}, nil); err == nil {
			t.Errorf("%q was taken", n)
		}
	}
}
