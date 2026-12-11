package tray

import "testing"

func TestTrayLocale(t *testing.T) {
	for _, test := range []struct{ locale, want string }{
		{"zh", "立即重启"}, {"zh_CN", "立即重启"}, {"zh-Hans-CN", "立即重启"},
		{"zh-TW", "Restart now"}, {"zh-Hant", "Restart now"}, {"en-US", "Restart now"}, {"", "Restart now"},
	} {
		if got := trayWordsForLocale(test.locale).restart; got != test.want {
			t.Errorf("locale %q: got %q, want %q", test.locale, got, test.want)
		}
	}
}
