package desktop

import "testing"

func TestNativePromptLanguage(t *testing.T) {
	var w, other Window
	w.setLanguage("zh-CN")
	if v := w.prompts(); v.allow != "仅允许一次" || v.cancel != "取消" || v.open != "打开" {
		t.Fatal(v)
	}
	if other.prompts().allow != "Allow once" {
		t.Fatal("language leaked across windows")
	}
	w.setLanguage("en")
	if w.prompts().open != "Open" {
		t.Fatal("did not follow language switch")
	}
	w.setLanguage("unrecognized")
	if w.prompts().cancel != "Cancel" {
		t.Fatal("untrusted language selected custom text")
	}
}
