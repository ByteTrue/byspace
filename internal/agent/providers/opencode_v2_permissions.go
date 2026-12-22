package providers

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Keep native reply routing and option values out of the public question card.
type openCodePending struct {
	replying bool
	card     map[string]any
	owner    string
	fields   []openCodeField
}

// The event stream covers every session sharing the server. A child can ask
// before its first roster snapshot, so verify the native relationship on demand.
func (s *OpenCodeSession) handleV2Approval(kind string, data map[string]any) {
	if kind == "form.created" {
		data, _ = data["form"].(map[string]any)
	}
	owner, id := openCodeString(data["sessionID"]), openCodeString(data["id"])
	if kind == "permission.replied" {
		id = openCodeString(data["requestID"])
	}
	if id == "" || owner == "" {
		return
	}
	created := kind == "permission.asked" || kind == "form.created"
	if created && owner != s.sessionID {
		if s.httpClient == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var child struct{ ID, ParentID string }
		if s.readV2State(ctx, url.PathEscape(owner), &child) != nil || child.ID != owner || child.ParentID != s.sessionID {
			return
		}
	}
	s.mu.Lock()
	p := s.pendingPermissions[id]
	if s.closed || (created && p != nil) {
		s.mu.Unlock()
		return
	}
	var event map[string]any
	if created {
		var card map[string]any
		if kind == "form.created" {
			card = s.addOpenCodeFormLocked(data)
		} else {
			card = s.addOpenCodePermissionLocked(data)
		}
		if card == nil {
			s.mu.Unlock()
			return
		}
		event = map[string]any{"type": "permission_requested", "request": card}
	} else {
		if p == nil || p.owner != owner || (p.fields != nil) != strings.HasPrefix(kind, "form.") {
			s.mu.Unlock()
			return
		}
		delete(s.pendingPermissions, id)
		event = map[string]any{"type": "permission_resolved", "requestId": id}
	}
	subs := s.copyOpenCodeSubscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		fn(event)
	}
	if created {
		s.autoAcceptOpenCodePermission(id)
	}
}

// Subscribe first so requests created during the snapshots are queued on the
// stream. Each endpoint is authoritative only for that owner and request kind.
func (s *OpenCodeSession) recoverOpenCodeApprovals(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.mu.Lock()
	turn := s.activeTurnID
	s.mu.Unlock()
	recoverOwner := func(owner string) {
		for _, kind := range []string{"permission", "form"} {
			var page struct{ Data []map[string]any }
			s.mu.Lock()
			before := make(map[string]*openCodePending)
			for id, p := range s.pendingPermissions {
				if p.owner == owner && (p.fields != nil) == (kind == "form") {
					before[id] = p
				}
			}
			s.mu.Unlock()
			if s.readV2Session(ctx, "/"+url.PathEscape(owner)+"/"+kind, &page) != nil || page.Data == nil {
				continue
			}
			s.mu.Lock()
			if s.closed || s.activeTurnID != turn {
				s.mu.Unlock()
				return
			}
			var events []map[string]any
			for _, raw := range page.Data {
				id := openCodeString(raw["id"])
				if id == "" || openCodeString(raw["sessionID"]) != owner {
					continue
				}
				if before[id] != nil || s.pendingPermissions[id] != nil {
					delete(before, id)
					continue
				}
				var card map[string]any
				if kind == "form" {
					card = s.addOpenCodeFormLocked(raw)
				} else {
					card = s.addOpenCodePermissionLocked(raw)
				}
				if card != nil {
					events = append(events, map[string]any{"type": "permission_requested", "request": card})
				}
			}
			for id, p := range before {
				if p == s.pendingPermissions[id] && !p.replying {
					delete(s.pendingPermissions, id)
					events = append(events, map[string]any{"type": "permission_resolved", "requestId": id})
				}
			}
			subs := s.copyOpenCodeSubscribersLocked()
			s.mu.Unlock()
			for _, e := range events {
				for _, fn := range subs {
					fn(e)
				}
				if card, ok := e["request"].(map[string]any); ok {
					s.autoAcceptOpenCodePermission(openCodeString(card["id"]))
				}
			}
		}
	}
	recoverOwner(s.sessionID)
	var children struct {
		Data []struct{ ID, ParentID string }
	}
	if s.readV2Session(ctx, "?parentID="+url.QueryEscape(s.sessionID), &children) == nil {
		for _, child := range children.Data {
			if child.ID != "" && child.ParentID == s.sessionID {
				recoverOwner(child.ID)
			}
		}
	}
}

type openCodeField struct {
	key, kind        string
	required, custom bool
	values           map[string]string
	when             []openCodeCondition
	blocked          bool
}

type openCodeCondition struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

// OpenCode 2.5.1 Form.When only references earlier fields. A missing answer
// fails both operators, including neq. Multiselect compares by membership.
func (f openCodeField) active(answers map[string]any) bool {
	for _, c := range f.when {
		a, ok := answers[c.Key]
		if !ok {
			return false
		}
		match := a == c.Value
		if list, ok := a.([]string); ok {
			value, isString := c.Value.(string)
			match = isString && slices.Contains(list, value)
		}
		if (c.Op == "eq") != match {
			return false
		}
	}
	return true
}

// Cards answer with labels. Translate the predicate into the same space without
// exposing native option values or trusting client-supplied visibility on reply.
func (c openCodeCondition) forCard(source openCodeField) openCodeCondition {
	for label, value := range source.values {
		if value == c.Value {
			c.Value = label
			break
		}
	}
	return c
}

func (s *OpenCodeSession) addOpenCodeFormLocked(form map[string]any) map[string]any {
	id := openCodeString(form["id"])
	if id == "" || s.pendingPermissions[id] != nil {
		return nil
	}
	fields, _ := form["fields"].([]any)
	pending := &openCodePending{owner: openCodeString(form["sessionID"])}
	questions := make([]any, 0, len(fields))
	previous := map[string]openCodeField{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		f := openCodeField{key: openCodeString(field["key"]), kind: openCodeString(field["type"]), required: field["required"] == true, custom: field["custom"] == true, values: map[string]string{}}
		if f.key == "" || field["hidden"] == true {
			continue
		}
		title := cmp.Or(openCodeString(field["title"]), f.key)
		message := cmp.Or(openCodeString(field["description"]), title)
		if f.kind == "external" {
			link := openCodeString(field["url"])
			f.required = true
			f.blocked = !safeQuestionURL(link)
			// Keep cancellation available without offering a bad link.
			if f.blocked {
				link = ""
			}
			questions = append(questions, externalQuestion(f.key, title, message, link))
			pending.fields = append(pending.fields, f)
			continue
		}
		opts, _ := field["options"].([]any)
		options := make([]any, 0, len(opts))
		for _, opt := range opts {
			o, _ := opt.(map[string]any)
			label := openCodeString(o["label"])
			if label == "" {
				continue
			}
			f.values[label] = openCodeString(o["value"])
			options = append(options, map[string]any{"label": label, "description": openCodeString(o["description"])})
		}
		if f.kind == "boolean" {
			options = []any{map[string]any{"label": "true"}, map[string]any{"label": "false"}}
		}
		question := map[string]any{"id": f.key, "question": message, "header": title, "options": options, "multiSelect": f.kind == "multiselect", "allowOther": f.custom, "allowEmpty": !f.required, "placeholder": openCodeString(field["placeholder"])}
		conditions, _ := field["when"].([]any)
		var when []openCodeCondition
		for _, raw := range conditions {
			rule, _ := raw.(map[string]any)
			c := openCodeCondition{Key: openCodeString(rule["key"]), Op: openCodeString(rule["op"]), Value: rule["value"]}
			if c.Op != "eq" && c.Op != "neq" {
				return nil
			}
			f.when = append(f.when, c)
			when = append(when, c.forCard(previous[c.Key]))
		}
		if len(when) > 0 {
			question["when"] = when
		}
		previous[f.key] = f
		questions = append(questions, question)
		pending.fields = append(pending.fields, f)
	}
	if len(questions) == 0 {
		return nil
	}
	pending.card = map[string]any{"id": id, "provider": "opencode", "name": "question", "kind": "question", "title": openCodeString(form["title"]), "input": map[string]any{"questions": questions}}
	s.pendingPermissions[id] = pending
	return pending.card
}

func (p *openCodePending) formAnswer(response map[string]any) (map[string]any, error) {
	input, _ := response["updatedInput"].(map[string]any)
	answers, _ := input["answers"].(map[string]any)
	if answers == nil {
		return nil, fmt.Errorf("OpenCode form requires answers")
	}
	result := map[string]any{}
	for _, f := range p.fields {
		if !f.active(result) {
			continue
		}
		raw, ok := answers[f.key]
		if !f.required && (!ok || raw == "") {
			continue
		}
		value := f.answer(raw)
		if value == nil {
			return nil, fmt.Errorf("invalid answer for OpenCode field %q", f.key)
		}
		result[f.key] = value
	}
	return result, nil
}

func (f openCodeField) answer(raw any) any {
	text, isString := raw.(string)
	switch f.kind {
	case "external":
		if !f.blocked && (raw == true || raw == "true") {
			return true
		}
	case "string":
		if !isString || text == "" {
			return nil
		}
		if value, ok := f.values[text]; ok {
			return value
		}
		if f.custom || len(f.values) == 0 {
			return text
		}
	case "boolean":
		if raw == true || raw == "true" {
			return true
		}
		if raw == false || raw == "false" {
			return false
		}
	case "number", "integer":
		n, ok := raw.(float64)
		if isString {
			var err error
			n, err = strconv.ParseFloat(strings.TrimSpace(text), 64)
			ok = err == nil
		}
		if ok && !math.IsInf(n, 0) && !math.IsNaN(n) && (f.kind != "integer" || math.Trunc(n) == n) {
			return n
		}
	case "multiselect":
		// The web card joins labels with comma-space. Match whole labels longest
		// first: both a label and a custom response can themselves contain commas.
		var values []string
		for text != "" {
			best := ""
			for label := range f.values {
				if len(label) > len(best) && (text == label || strings.HasPrefix(text, label+", ")) {
					best = label
				}
			}
			if best == "" {
				if f.custom {
					return append(values, text)
				}
				return nil
			}
			values = append(values, f.values[best])
			text = strings.TrimPrefix(text[len(best):], ", ")
		}
		if len(values) > 0 {
			return values
		}
	}
	return nil
}
