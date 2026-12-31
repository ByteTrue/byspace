package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

type profile struct {
	Color string `json:"color"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
}

var colors = []string{"violet", "sky", "emerald", "orange", "pink", "indigo", "teal", "red", "amber", "blue"}
var slugSeparators = regexp.MustCompile("[^a-z0-9]+")
var slugPattern = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

func (h *Host) profiles() ([]profile, error) {
	list := []profile{}
	data, err := os.ReadFile(filepath.Join(h.home, "browser-profiles.json"))
	if os.IsNotExist(err) {
		return list, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &list) != nil || list == nil {
		return nil, errors.New("Invalid browser profiles")
	}
	for _, p := range list {
		if p.Slug == "default" || !slugPattern.MatchString(p.Slug) || len(p.Slug) > 48 || p.Name == "" || !slices.Contains(colors, p.Color) {
			return nil, errors.New("Invalid browser profile")
		}
	}
	return list, nil
}

func (h *Host) profileRoot(slug string) string {
	return filepath.Join(h.home, "Browser", fmt.Sprintf("%x", sha256.Sum256([]byte(slug))))
}

func (h *Host) profileCommand(cmd string, args json.RawMessage) (any, error) {
	list, err := h.profiles()
	if cmd == "browser.listProfiles" {
		return list, err
	}
	fail := func(code string) (any, error) { return fields{"ok": false, "code": code}, nil }
	if err != nil {
		return nil, err
	}
	var p profile
	if json.Unmarshal(args, &p) != nil {
		return fail("invalid")
	}
	p.Name = strings.TrimSpace(p.Name)
	if cmd == "browser.clearProfile" && p.Slug == "" {
		p.Slug = "default"
	}
	i := slices.IndexFunc(list, func(q profile) bool { return p.Slug == q.Slug })
	if p.Slug == "default" && cmd != "browser.clearProfile" || strings.EqualFold(p.Name, "default") {
		return fail("reserved")
	}
	if cmd != "browser.createProfile" && i < 0 && p.Slug != "default" {
		if cmd == "browser.clearProfile" {
			return nil, errors.New("Unknown browser profile")
		}
		return fail("not_found")
	}
	reply := fields{"ok": true}
	switch cmd {
	case "browser.clearProfile", "browser.removeProfile":
		if h.profileUse[p.Slug] > 0 {
			return nil, errors.New("Close this profile's browser tabs in all windows before clearing data")
		}
		if err := h.clearStores(h.profileRoot(p.Slug)); err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(h.home)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if err := root.RemoveAll(filepath.Join("Browser", filepath.Base(h.profileRoot(p.Slug)))); err != nil {
			return nil, err
		}
		if cmd == "browser.clearProfile" {
			return nil, nil
		}
		list = slices.Delete(list, i, i+1)
	case "browser.createProfile", "browser.renameProfile":
		if p.Name == "" || len(utf16.Encode([]rune(p.Name))) > 80 {
			return fail("invalid")
		}
		if cmd == "browser.createProfile" {
			if p.Slug != "" {
				return fail("invalid")
			}
			base := slugSeparators.ReplaceAllString(strings.ToLower(p.Name), "-")
			base = strings.Trim(base[:min(len(base), 48)], "-")
			if base == "" {
				base = "profile-" + strings.ToLower(rand.Text()[:8])
			}
			if base == "default" {
				return fail("reserved")
			}
			p.Slug = base
			for n := 2; slices.ContainsFunc(list, func(q profile) bool { return q.Slug == p.Slug }); n++ {
				suffix := fmt.Sprintf("-%d", n)
				p.Slug = strings.TrimRight(base[:min(48-len(suffix), len(base))], "-") + suffix
			}
			if p.Color == "" {
				p.Color = colors[len(list)%len(colors)]
				for _, c := range colors {
					if !slices.ContainsFunc(list, func(q profile) bool { return q.Color == c }) {
						p.Color = c
						break
					}
				}
			}
		}
		if !slices.Contains(colors, p.Color) {
			return fail("invalid")
		}
		for j, q := range list {
			if i != j && strings.EqualFold(norm.NFC.String(q.Name), norm.NFC.String(p.Name)) {
				return fail("duplicate")
			}
		}
		if i < 0 {
			list = append(list, p)
		} else {
			list[i] = p
		}
		reply["profile"] = p
	default:
		return fail("invalid")
	}
	if save(h.home, "browser-profiles.json", list) != nil {
		return fail("io")
	}
	return reply, nil
}
