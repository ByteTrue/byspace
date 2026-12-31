package desktop

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalProfileNames(t *testing.T) {
	h := Host{home: t.TempDir(), profileUse: map[string]int{}}
	call := func(cmd, slug, name string) fields {
		raw, _ := json.Marshal(profile{Name: name, Slug: slug, Color: "sky"})
		v, e := h.profileCommand("browser."+cmd, raw)
		if e != nil {
			t.Fatal(e)
		}
		return v.(fields)
	}
	first := call("createProfile", "", "Café")["profile"].(profile)
	other := call("createProfile", "", "Other")["profile"].(profile)
	for _, x := range []struct{ cmd, slug string }{{"createProfile", ""}, {"renameProfile", other.Slug}} {
		if v := call(x.cmd, x.slug, " CAFE\u0301 "); v["code"] != "duplicate" {
			t.Errorf("canonical %s: %v", x.cmd, v)
		}
	}
	if v := call("createProfile", "", strings.Repeat("a", 81)); v["code"] != "invalid" {
		t.Fatal(v)
	}
	if v := call("createProfile", "", "Default"); v["code"] != "reserved" {
		t.Fatal(v)
	}
	if v := call("renameProfile", first.Slug, "Cafe\u0301"); v["ok"] != true || v["profile"].(profile).Slug != first.Slug {
		t.Fatal(v)
	}
	list, e := h.profiles()
	if e != nil || len(list) != 2 || list[1] != other {
		t.Fatal(list, e)
	}
}

func TestLocalClearRefused(t *testing.T) {
	h := Host{home: t.TempDir(), profileUse: map[string]int{"default": 1}}
	if _, e := h.profileCommand("browser.clearProfile", json.RawMessage(`{"slug":"default"}`)); e == nil || !strings.Contains(e.Error(), "Close this profile") {
		t.Fatal(e)
	}
}
