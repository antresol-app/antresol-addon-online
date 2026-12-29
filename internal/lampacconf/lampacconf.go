// Package lampacconf reads and changes a few settings of Lampac itself, in
// its init.conf: the accounts of its sources, which of them go through the
// proxy, and that proxy. The file is the only place they are kept, so they
// never differ from what the admin wrote there by hand, and they outlive the
// Lampac container.
//
// Lampac looks at the file's time once a second and applies a newer one
// without a restart. In a container the file is mounted by itself, so it is
// written in place: a new file moved over it would stay unseen there.
//
// Everything else in the file stays as it is, comments and order included.
package lampacconf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/tailscale/hujson"
)

// DefaultPath is where compose.yml's shared folder puts the file (README).
const DefaultPath = "/lampac/init.conf"

// maxSize bounds what is read as the file.
const maxSize = 4 << 20

// The states of the file.
const (
	StateOK       = "ok"
	StateNone     = "none"     // not there: no shared folder
	StateReadonly = "readonly" // there, but the server may not write it
	StateInvalid  = "invalid"  // not JSON (with comments) as Lampac reads it
)

// The ways a source signs in.
const (
	KindNone  = ""
	KindLogin = "login"
	KindToken = "token"
)

// Error is why a change is refused; its text is the admin's (Russian).
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

var (
	errNone     = &Error{"Общей папки с Lampac нет: эти настройки недоступны"}
	errReadonly = &Error{"Сервер не может записать init.conf: нет прав"}
	errInvalid  = &Error{"init.conf не читается: исправьте его в самом файле"}
)

// Source is what the file says of one source. Its password or token is never
// given, only whether there is one.
type Source struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Login     string `json:"login"`
	SecretSet bool   `json:"secretSet"`
	Proxy     bool   `json:"proxy"`
}

// Proxy is Lampac's common proxy, asked by the sources set to go through it.
type Proxy struct {
	URL         string `json:"url"`
	Username    string `json:"username"`
	PasswordSet bool   `json:"passwordSet"`
	// Manual: the file has more than one address, or a list from elsewhere;
	// it is left to the file.
	Manual bool `json:"manual"`
}

// View is the file as the page shows it.
type View struct {
	State   string   `json:"state"`
	Sources []Source `json:"sources"`
	Proxy   Proxy    `json:"proxy"`
}

// SourceSave is a change of one source. Secret nil keeps the saved one.
type SourceSave struct {
	Name   string  `json:"name"`
	Kind   string  `json:"kind"`
	Login  string  `json:"login"`
	Secret *string `json:"secret"`
	Proxy  bool    `json:"proxy"`
}

// ProxySave is a change of the common proxy: URL "" removes it, Password nil
// keeps the saved one.
type ProxySave struct {
	URL      string  `json:"url"`
	Username string  `json:"username"`
	Password *string `json:"password"`
}

// File is Lampac's init.conf.
type File struct {
	Path string
	mu   sync.Mutex
}

// notSources are the sections of Lampac itself that have a login, a token or
// a proxy of their own without being a source.
var notSources = []string{"accsdb", "cub", "globalproxy", "jacred", "listen", "music", "oidcauth", "online",
	"posterapi", "proxy", "qrauth", "serverproxy", "sisi", "telegramauth", "telegramauthbot", "tmdb", "torrserver"}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func sourceName(s string) bool {
	return nameRe.MatchString(s) && !slices.Contains(notSources, strings.ToLower(s))
}

// View reads the file.
func (f *File) View() (View, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := View{State: StateOK, Sources: []Source{}}
	d, err := f.read()
	switch {
	case errors.Is(err, errNone):
		v.State = StateNone
		return v, nil
	case errors.Is(err, errInvalid):
		v.State = StateInvalid
		return v, nil
	case errors.Is(err, errReadonly):
		v.State = StateReadonly
		return v, nil
	case err != nil:
		return v, err
	}
	for _, m := range d.root.Members {
		name := m.Name.Value.(hujson.Literal).String()
		o, ok := m.Value.Value.(*hujson.Object)
		if !ok || !sourceName(name) || last(d.root, name) != o {
			continue
		}
		s := Source{Name: name, Kind: kindOf(o), Proxy: flag(o, "useproxy")}
		switch s.Kind {
		case KindToken:
			s.SecretSet = true
		case KindLogin:
			s.Login, s.SecretSet = str(o, "login"), str(o, "passwd") != ""
		}
		if s.Kind != KindNone || s.Proxy {
			v.Sources = append(v.Sources, s)
		}
	}
	p, _ := readProxy(d.root)
	v.Proxy = p
	return v, nil
}

// Has says whether the file has a section called name, whatever its case.
func (f *File) Has(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, err := f.read()
	return err == nil && slices.ContainsFunc(d.root.Members, func(m hujson.ObjectMember) bool {
		return strings.EqualFold(m.Name.Value.(hujson.Literal).String(), name)
	})
}

// kindOf is how a source's section signs in; a token goes before a login.
func kindOf(o *hujson.Object) string {
	switch {
	case str(o, "token") != "":
		return KindToken
	case str(o, "login") != "" || str(o, "passwd") != "":
		return KindLogin
	}
	return KindNone
}

// SaveSource puts a source's sign-in and proxy into its section. The section
// is found whatever the case of the name typed; Lampac itself tells the case
// apart, so known (the names Lampac gives its sources) corrects a new one.
func (f *File) SaveSource(in SourceSave, known []string) error {
	name := strings.TrimSpace(in.Name)
	login := strings.TrimSpace(in.Login)
	if !sourceName(name) {
		return &Error{"Укажите имя источника так, как оно записано в настройках Lampac"}
	}
	return f.change(func(root *hujson.Object) error {
		name = spelled(root, name, known)
		o, err := section(root, name)
		if err != nil {
			return err
		}
		secret := ""
		if in.Secret != nil {
			secret = strings.TrimSpace(*in.Secret)
		}
		// a section may have both: the fields of the other way in go only when
		// the way in is changed
		other := in.Kind != kindOf(o)
		switch in.Kind {
		case KindNone:
			if !in.Proxy {
				return &Error{"Укажите вход или включите прокси"}
			}
			drop(o, "login", "passwd", "token")
		case KindLogin:
			if secret == "" {
				secret = str(o, "passwd")
			}
			if login == "" || secret == "" {
				return &Error{"Укажите логин и пароль"}
			}
			signIn(o, login != str(o, "login") || secret != str(o, "passwd"))
			set(o, 2, "login", hujson.String(login))
			set(o, 2, "passwd", hujson.String(secret))
			if other {
				drop(o, "token")
			}
		case KindToken:
			if secret == "" {
				secret = str(o, "token")
			}
			if secret == "" {
				return &Error{"Укажите токен"}
			}
			signIn(o, secret != str(o, "token"))
			set(o, 2, "token", hujson.String(secret))
			if other {
				drop(o, "login", "passwd")
			}
		default:
			return &Error{"Неизвестный способ входа"}
		}
		if in.Proxy {
			set(o, 2, "useproxy", hujson.Bool(true))
		} else {
			drop(o, "useproxy")
		}
		return nil
	})
}

// signIn turns the source on when its account is new: those that need one
// are off in Lampac until they have it.
func signIn(o *hujson.Object, changed bool) {
	if changed && !flag(o, "enable") {
		set(o, 2, "enable", hujson.Bool(true))
	}
}

// RemoveSource takes a source's sign-in and proxy out; a section that held
// nothing else, not even a comment, goes whole. An account's "enable": true
// (signIn) goes with it: whether the source works without one is Lampac's
// own default again.
func (f *File) RemoveSource(name string) error {
	if !sourceName(name) {
		return &Error{"Неверный источник"}
	}
	return f.change(func(root *hujson.Object) error {
		o, ok := last(root, name).(*hujson.Object)
		if !ok {
			return nil
		}
		signed := kindOf(o) != KindNone
		drop(o, "login", "passwd", "token", "useproxy")
		if signed && flag(o, "enable") {
			drop(o, "enable")
		}
		if len(o.Members) == 0 && !comment(o.AfterExtra) {
			drop(root, name)
		}
		return nil
	})
}

// SaveProxy puts the common proxy into the file, or takes it out.
func (f *File) SaveProxy(in ProxySave) error {
	raw := strings.TrimSpace(in.URL)
	if raw != "" {
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || !slices.Contains([]string{"http", "https", "socks4", "socks5"}, u.Scheme) || u.Hostname() == "" ||
			u.Port() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
			return &Error{"Укажите адрес прокси вида socks5://192.0.2.10:1080, логин и пароль отдельно"}
		}
		raw = u.Scheme + "://" + u.Host
	}
	return f.change(func(root *hujson.Object) error {
		was, password := readProxy(root)
		if was.Manual {
			return &Error{"Прокси задан в init.conf списком: меняйте его там"}
		}
		if raw == "" {
			if o, ok := last(root, "proxy").(*hujson.Object); ok {
				drop(o, "list", "useAuth", "username", "password")
				if len(o.Members) == 0 && !comment(o.AfterExtra) {
					drop(root, "proxy")
				}
			}
			return nil
		}
		o, err := section(root, "proxy")
		if err != nil {
			return err
		}
		if in.Password != nil {
			password = *in.Password
		}
		set(o, 2, "list", &hujson.Array{Elements: []hujson.Value{{Value: hujson.String(raw)}}})
		username := strings.TrimSpace(in.Username)
		if username == "" {
			drop(o, "useAuth", "username", "password")
			return nil
		}
		set(o, 2, "useAuth", hujson.Bool(true))
		set(o, 2, "username", hujson.String(username))
		set(o, 2, "password", hujson.String(password))
		return nil
	})
}

// readProxy is the common proxy and its password. An address may carry the
// sign-in itself (scheme://user:password@host).
func readProxy(root *hujson.Object) (Proxy, string) {
	o, ok := last(root, "proxy").(*hujson.Object)
	if !ok {
		return Proxy{}, ""
	}
	var list []hujson.Value
	if a, ok := last(o, "list").(*hujson.Array); ok {
		list = a.Elements
	}
	if len(list) > 1 || str(o, "file") != "" || str(o, "url") != "" {
		return Proxy{Manual: true}, ""
	}
	if len(list) == 0 {
		return Proxy{}, ""
	}
	l, ok := list[0].Value.(hujson.Literal)
	if !ok {
		return Proxy{Manual: true}, ""
	}
	p, password := Proxy{URL: l.String()}, ""
	if flag(o, "useAuth") {
		p.Username, password = str(o, "username"), str(o, "password")
	}
	if at := strings.LastIndex(p.URL, "@"); at >= 0 {
		scheme, user := "", p.URL[:at]
		if i := strings.Index(user, "://"); i >= 0 {
			scheme, user = user[:i+3], user[i+3:]
		}
		p.URL = scheme + p.URL[at+1:]
		p.Username, password, _ = strings.Cut(user, ":")
	}
	p.PasswordSet = password != ""
	return p, password
}

// doc is the parsed file.
type doc struct {
	bom  []byte
	tree hujson.Value
	root *hujson.Object
	raw  []byte // the file's bytes as read
}

var bom = []byte("\xef\xbb\xbf")

// read reads the file, and says whether it can be changed.
func (f *File) read() (*doc, error) {
	st, err := os.Stat(f.Path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
		return nil, errNone
	} else if errors.Is(err, fs.ErrPermission) {
		return nil, errReadonly
	} else if err != nil {
		return nil, fmt.Errorf("lampac's init.conf: %w", err)
	}
	h, err := os.OpenFile(f.Path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrPermission) || isReadonly(err) {
		return nil, errReadonly
	} else if err != nil {
		return nil, fmt.Errorf("lampac's init.conf: %w", err)
	}
	defer h.Close()
	b, err := io.ReadAll(io.LimitReader(h, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("lampac's init.conf: %w", err)
	}
	if len(b) > maxSize {
		return nil, errInvalid
	}
	d := &doc{raw: b}
	if bytes.HasPrefix(b, bom) {
		d.bom, b = bom, b[len(bom):]
	}
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}\n")
	}
	if d.tree, err = hujson.Parse(b); err != nil {
		return nil, errInvalid // the error quotes the file: a secret may be near
	}
	root, ok := d.tree.Value.(*hujson.Object)
	if !ok {
		return nil, errInvalid
	}
	d.root = root
	return d, nil
}

// change applies fn to the file as it is now, and writes it back when it
// changed anything.
func (f *File) change(fn func(root *hujson.Object) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, err := f.read()
	if err != nil {
		return err
	}
	before := d.tree.Pack()
	if err := fn(d.root); err != nil {
		return err
	}
	after := d.tree.Pack()
	if bytes.Equal(before, after) {
		return nil
	}
	plain, err := hujson.Standardize(bytes.Clone(after))
	if err != nil || !json.Valid(plain) {
		return errors.New("lampac's init.conf: the change does not read back")
	}
	return f.write(append(bytes.Clone(d.bom), after...), d.raw)
}

// write puts b in the same file in place of old, what it held.
func (f *File) write(b, old []byte) error {
	h, err := os.OpenFile(f.Path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("lampac's init.conf: %w", err)
	}
	defer h.Close()
	if err := rewrite(h, b, old); err != nil {
		return fmt.Errorf("lampac's init.conf: %w", err)
	}
	return h.Close()
}

// target is what rewrite needs of a file.
type target interface {
	io.WriterAt
	Truncate(size int64) error
	Sync() error
}

// rewrite puts b in h in one go, padded to the old length first, so that
// Lampac never finds it empty or cut short. When that fails (a full disk) the
// old bytes are put back.
func rewrite(h target, b, old []byte) error {
	put := func(b []byte, over int) error {
		padded := b
		if n := over - len(b); n > 0 {
			padded = append(bytes.Clone(b), bytes.Repeat([]byte(" "), n)...)
		}
		if _, err := h.WriteAt(padded, 0); err != nil {
			return err
		}
		if err := h.Truncate(int64(len(b))); err != nil {
			return err
		}
		return h.Sync()
	}
	err := put(b, len(old))
	if err == nil {
		return nil
	}
	if back := put(old, 0); back != nil {
		return fmt.Errorf("%w; the old text is not put back: %w", err, back)
	}
	return err
}

// spelled is name as the file writes it, else as known does, else as typed.
func spelled(root *hujson.Object, name string, known []string) string {
	if last(root, name) != nil {
		return name
	}
	for _, m := range root.Members {
		if n := m.Name.Value.(hujson.Literal).String(); strings.EqualFold(n, name) {
			return n
		}
	}
	for _, n := range known {
		if strings.EqualFold(n, name) {
			return n
		}
	}
	return name
}

// last is the value of o's member name (the last one, as Lampac takes it), nil without one.
func last(o *hujson.Object, name string) hujson.ValueTrimmed {
	for _, m := range slices.Backward(o.Members) {
		if m.Name.Value.(hujson.Literal).String() == name {
			return m.Value.Value
		}
	}
	return nil
}

func str(o *hujson.Object, name string) string {
	if l, ok := last(o, name).(hujson.Literal); ok && l.Kind() == '"' {
		return l.String()
	}
	return ""
}

func flag(o *hujson.Object, name string) bool {
	l, ok := last(o, name).(hujson.Literal)
	return ok && l.Bool()
}

// section is root's object called name, made when there is none.
func section(root *hujson.Object, name string) (*hujson.Object, error) {
	switch v := last(root, name).(type) {
	case nil:
		o := &hujson.Object{}
		set(root, 1, name, o)
		return o, nil
	case *hujson.Object:
		return v, nil
	}
	return nil, errInvalid // a section Lampac would not read either
}

// set gives o's member name the value v; a new member goes last, on a line of
// its own at depth.
func set(o *hujson.Object, depth int, name string, v hujson.ValueTrimmed) {
	for i, m := range slices.Backward(o.Members) {
		if m.Name.Value.(hujson.Literal).String() == name {
			o.Members[i].Value.Value = v
			return
		}
	}
	if len(o.Members) == 0 && len(o.AfterExtra) == 0 {
		o.AfterExtra = hujson.Extra("\n" + strings.Repeat("  ", depth-1))
	}
	o.Members = append(o.Members, hujson.ObjectMember{
		Name:  hujson.Value{BeforeExtra: hujson.Extra("\n" + strings.Repeat("  ", depth)), Value: hujson.String(name)},
		Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: v},
	})
}

// drop takes the members called names out of o. The comments before them stay:
// they may be of the line above, or a setting the person has commented out.
func drop(o *hujson.Object, names ...string) {
	kept := make([]hujson.ObjectMember, 0, len(o.Members))
	var notes hujson.Extra // the comments that wait for the next member kept
	for _, m := range o.Members {
		if slices.Contains(names, m.Name.Value.(hujson.Literal).String()) {
			if comment(m.Name.BeforeExtra) {
				notes = join(notes, m.Name.BeforeExtra)
			}
			continue
		}
		m.Name.BeforeExtra, notes = join(notes, m.Name.BeforeExtra), nil
		kept = append(kept, m)
	}
	if len(kept) == len(o.Members) {
		return
	}
	o.Members = kept
	o.AfterExtra = join(notes, o.AfterExtra)
	if len(kept) == 0 {
		return
	}
	// what followed the comma of the new last member is not a trailing comma
	if l := &kept[len(kept)-1].Value; l.AfterExtra != nil {
		if comment(l.AfterExtra) {
			o.AfterExtra = append(bytes.Clone(l.AfterExtra), o.AfterExtra...)
		}
		l.AfterExtra = nil
	}
}

// comment: e is more than whitespace.
func comment(e hujson.Extra) bool { return len(bytes.TrimSpace(e)) > 0 }

// join puts the comments a before b, on lines of their own; the indent of
// what followed them goes.
func join(a, b hujson.Extra) hujson.Extra {
	if len(a) == 0 {
		return b
	}
	a = bytes.TrimRight(a, " \t")
	if !bytes.HasPrefix(bytes.TrimLeft(b, " \t\r"), []byte("\n")) {
		if !bytes.HasSuffix(a, []byte("\n")) {
			a = append(bytes.Clone(a), '\n')
		}
		return slices.Concat(a, b)
	}
	a = bytes.TrimSuffix(bytes.TrimSuffix(a, []byte("\n")), []byte("\r"))
	return slices.Concat(a, b)
}
