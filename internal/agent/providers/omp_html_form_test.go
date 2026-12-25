package providers

import (
	"reflect"
	"testing"
)

func TestOMPHTMLFormMapsNamedControlsAndNativeValues(t *testing.T) {
	html := `<form><label>Name <input name="name" placeholder="Your name"></label><fieldset><legend>Color</legend><label><input type="radio" name="color" value="r"> Red</label><label><input type="radio" name="color" value="b" checked> Blue</label><label><input type="checkbox" name="flags" value="x" checked> X</label><label><input type="checkbox" name="flags" value="y"> Y</label><label>Size <select name="size"><option value="s">Small</option><option value="l" selected>Large</option></select></label></fieldset></form>`
	request, ok := mapOMPUIRequest(map[string]any{"id": "form-2", "method": "form", "html": html})
	if !ok {
		t.Fatal("form was not mapped")
	}
	questions := request["input"].(map[string]any)["questions"].([]any)
	if len(questions) != 4 || questions[0].(map[string]any)["submitOnDismiss"] != true || questions[1].(map[string]any)["submitOnDismiss"] == true {
		t.Fatalf("questions=%#v", questions)
	}
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{"form-2": request}}
	answers := map[string]any{"name": "Ada", "color": "Blue", "flags": []any{"X"}, "size": "Large"}
	if err := s.RespondToPermission("form-2", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": answers}}); err != nil {
		t.Fatal(err)
	}
	wire := <-transport.sends
	want := map[string]any{"name": "Ada", "color": "b", "flags": []string{"x"}, "size": "l"}
	if !reflect.DeepEqual(wire["data"], want) {
		t.Fatalf("form response=%#v, want %#v", wire["data"], want)
	}
}

func TestOMPHTMLFormPreservesCheckboxDefaultsAndRequired(t *testing.T) {
	questions, values, ok := mapOMPHTMLForm(`<form><label>Enabled <input type="checkbox" name="enabled" checked required></label><label>Tags <input type="checkbox" name="tags" value="a" checked required></label><label>Tags B <input type="checkbox" name="tags" value="b"></label></form>`)
	if !ok || len(questions) != 2 {
		t.Fatalf("questions=%#v ok=%t", questions, ok)
	}
	enabled := questions[0].(map[string]any)
	if enabled["multiSelect"] != false || enabled["allowEmpty"] != true || values["enabled"]["Enabled"] != "on" {
		t.Fatalf("single checkbox=%#v values=%#v", enabled, values)
	}
	tags := questions[1].(map[string]any)
	if tags["multiSelect"] != true || tags["allowEmpty"] != true || values["tags"]["Tags"] != "a" {
		t.Fatalf("checkbox group=%#v values=%#v", tags, values)
	}
}

func TestOMPHTMLFormSubmitsNativeDefaultsWhenNoAnswerWasChanged(t *testing.T) {
	request, ok := mapOMPUIRequest(map[string]any{"id": "form-default", "method": "form", "html": `<form><label>Mode <select name="mode"><option value="safe" selected>Safe</option><option value="fast">Fast</option></select></label></form>`})
	if !ok {
		t.Fatal("defaulted form did not map")
	}
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{"form-default": request}}
	if err := s.RespondToPermission("form-default", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	wire := <-transport.sends
	want := map[string]any{"mode": "safe"}
	if !reflect.DeepEqual(wire["data"], want) {
		t.Fatalf("data=%#v, want %#v", wire["data"], want)
	}
}

func TestOMPHTMLFormWithoutNamedFieldsIsCancelled(t *testing.T) {
	if _, ok := mapOMPUIRequest(map[string]any{"id": "form-empty", "method": "form", "html": "<form><button>Go</button></form>"}); ok {
		t.Fatal("form without answerable fields was mapped")
	}
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}, finish: closedSignal(), subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "extension_ui_request", "id": "form-empty", "method": "form", "html": "<form><button>Go</button></form>"})
	if response := <-transport.sends; response["cancelled"] != true {
		t.Fatalf("response=%#v", response)
	}
}
