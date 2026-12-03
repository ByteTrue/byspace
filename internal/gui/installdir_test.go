package gui

import (
	"errors"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

func TestInstallWordsEveryLanguage(t *testing.T) {
	for _, lang := range []string{"en", "zh", "zh-TW", "ja", "de"} {
		w, ok := installText[lang]
		if !ok {
			t.Fatalf("%s: missing install text", lang)
		}
		for name, s := range map[string]string{
			"title":   w.title,
			"ask":     w.ask,
			"install": w.install,
			"change":  w.change,
			"pick":    w.pick,
		} {
			if s == "" || strings.Contains(s, "%") {
				t.Errorf("%s %s = %q", lang, name, s)
			}
		}
		dir := `D:\Apps\BySpace`
		for _, tc := range []struct {
			err  error
			want []string
		}{
			{selfupdate.ErrNeedsAdmin, []string{dir}},
			{selfupdate.ErrDownloadFolder, []string{dir}},
			{errors.New("disk full"), []string{dir, "disk full"}},
		} {
			got := w.refusal(dir, tc.err)
			if strings.Contains(got, "%!") {
				t.Errorf("%s %v: %q", lang, tc.err, got)
			}
			for _, sub := range tc.want {
				if !strings.Contains(got, sub) {
					t.Errorf("%s %v: %q lacks %q", lang, tc.err, got, sub)
				}
			}
		}
		exe := `D:\Downloads\byspace-windows-amd64.exe`
		footer := w.footer(exe)
		if !strings.Contains(footer, exe) || strings.Contains(footer, "%!") || strings.Count(footer, exe) != 1 {
			t.Errorf("%s: footer %q does not name %q once", lang, footer, exe)
		}
	}
	if installWordsFor("fr") != installText["en"] {
		t.Error("unknown language must fall back to English")
	}
	if got := installText["en"].footer(""); got != "" {
		t.Errorf("empty exe footer = %q, want empty", got)
	}
}

func TestUnanswerableGuardsUnattendedSessions(t *testing.T) {
	for _, tc := range []struct {
		ci      string
		visible bool
		asked   bool
	}{
		{"", true, true},
		{"false", true, true},
		{"0", true, true},
		{"no", true, true},
		{"true", true, false},
		{"1", true, false},
		{"", false, false},
	} {
		if why := unanswerable(tc.ci, tc.visible); (why == "") != tc.asked {
			t.Errorf("CI=%q visible=%v: unanswerable = %q, want asked=%v", tc.ci, tc.visible, why, tc.asked)
		}
	}
}
