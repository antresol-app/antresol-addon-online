package lampacconf

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// TestLiveLampacConf changes a running Lampac's init.conf the way the page
// does and waits for Lampac to say it took it (its current.conf: the settings
// in force), without a restart. .github/workflows/lampac.yml runs it:
// LAMPAC_LIVE_CONF is the file, LAMPAC_LIVE_CONTAINER the container it is
// mounted in; without them it is skipped.
func TestLiveLampacConf(t *testing.T) {
	path, container := os.Getenv("LAMPAC_LIVE_CONF"), os.Getenv("LAMPAC_LIVE_CONTAINER")
	if path == "" || container == "" {
		t.Skip("LAMPAC_LIVE_CONF and LAMPAC_LIVE_CONTAINER are not set")
	}
	f := &File{Path: path}
	inForce := func(what string, ok func(map[string]map[string]any) bool) map[string]map[string]any {
		t.Helper()
		began := time.Now()
		for time.Since(began) < 30*time.Second {
			out, err := exec.Command("docker", "exec", container, "cat", "/lampac/current.conf").Output()
			var raw map[string]json.RawMessage
			if err == nil && json.Unmarshal(out, &raw) == nil {
				conf := map[string]map[string]any{}
				for k, v := range raw {
					var o map[string]any
					if json.Unmarshal(v, &o) == nil && o != nil {
						conf[k] = o
					}
				}
				if ok(conf) {
					t.Logf("%s: in force after %v", what, time.Since(began).Round(100*time.Millisecond))
					return conf
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("%s: not in force after 30 s", what)
		return nil
	}

	if err := f.SaveProxy(ProxySave{URL: "socks5://192.0.2.1:1080", Username: "me", Password: p("proxy-secret")}); err != nil {
		t.Fatal(err)
	}
	conf := inForce("the proxy", func(c map[string]map[string]any) bool {
		list, _ := c["proxy"]["list"].([]any)
		return slices.Contains(list, any("socks5://192.0.2.1:1080")) && c["proxy"]["password"] == "proxy-secret"
	})

	// any source that is off until it has an account
	var names []string
	for name, o := range conf {
		_, token := o["token"]
		if token && o["enable"] == false && o["plugin"] == name && sourceName(name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		t.Fatal("Lampac has no source that is off")
	}
	name := slices.Min(names)
	if err := f.SaveSource(SourceSave{Name: name, Kind: KindToken, Secret: p("source-secret"), Proxy: true}, nil); err != nil {
		t.Fatal(err)
	}
	inForce("the source "+name, func(c map[string]map[string]any) bool {
		return c[name]["token"] == "source-secret" && c[name]["enable"] == true && c[name]["useproxy"] == true
	})
	if err := f.RemoveSource(name); err != nil {
		t.Fatal(err)
	}
	inForce("the removal of "+name, func(c map[string]map[string]any) bool {
		return c[name]["token"] != "source-secret" && c[name]["enable"] == false && c[name]["useproxy"] == false
	})
	if err := f.SaveProxy(ProxySave{}); err != nil {
		t.Fatal(err)
	}
	inForce("the removal of the proxy", func(c map[string]map[string]any) bool {
		list, _ := c["proxy"]["list"].([]any)
		return len(list) == 0
	})
}
