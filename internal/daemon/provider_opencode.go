package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var openCodeID = regexp.MustCompile("^[A-Za-z0-9_-]{1,256}$")

// This is local daemon configuration only. No peer-provided URLs, ambient
// HTTP proxies, redirects, or fallback to another server on failure.
func (a *access) externalOpenCode() (string, error) {
	raw := os.Getenv("BYSPACE_OPENCODE_SERVER_URL")
	if v, ok := a.relay.live.Value("agents.openCodeServerURL"); ok {
		raw = str(v)
	}
	if raw == "" {
		return "", nil
	}
	u, e := url.Parse(raw)
	if e == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/") {
		if n, e := strconv.Atoi(u.Port()); e == nil && n > 0 && n < 65536 {
			return "http://127.0.0.1:" + strconv.Itoa(n), nil
		}
	}
	return "", errors.New("OpenCode requires a locally approved loopback server URL")
}

type openCodeConnection struct {
	dispatch                    string
	v2                          bool
	ctx                         context.Context
	client                      *http.Client
	endpoint, cwd, password, id string
	instructions                string
	sessionTools                []result
	binding                     string
	release                     func()
	promptOptions               result
	commands                    []result
	roles, parts                map[string]string
}

func openCodeClient(parent context.Context, endpoint, cwd, password string, release func()) *codexProcess {
	ctx, cancel := context.WithCancel(parent)
	client := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 10 * time.Second, IdleConnTimeout: 15 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	oc := &openCodeConnection{ctx: ctx, client: client, endpoint: endpoint, cwd: cwd, password: password, release: release, roles: map[string]string{}, parts: map[string]string{}}
	c := &codexProcess{protocol: "opencode", adapter: "opencode", openCode: oc, cancel: cancel, send: make(chan result, 8), messages: make(chan codexMessage, 32), done: make(chan struct{})}
	close(c.done)
	return c
}

func (o *openCodeConnection) requestMethod(ctx context.Context, method, path string, body result) (*http.Response, error) {
	var data io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		data = bytes.NewReader(b)
	}
	query := "directory="
	if strings.HasPrefix(path, "/api/") {
		query = "location%5Bdirectory%5D="
	}
	if !strings.Contains(path, "?") {
		path += "?" + query + url.QueryEscape(o.cwd)
	}
	req, e := http.NewRequestWithContext(ctx, method, o.endpoint+path, data)
	if e != nil {
		return nil, errors.New("Invalid OpenCode request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if o.password != "" {
		req.SetBasicAuth("opencode", o.password)
	}
	resp, e := o.client.Do(req)
	if e != nil {
		return nil, errors.New("OpenCode server unavailable")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, errors.New("OpenCode request rejected: " + resp.Status)
	}
	return resp, nil
}

func (o *openCodeConnection) call(path string, body result, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	return o.callMethod(method, path, body, out)
}
func (o *openCodeConnection) callMethod(method, path string, body result, out any) error {
	ctx, cancel := context.WithTimeout(o.ctx, 15*time.Second)
	defer cancel()
	resp, e := o.requestMethod(ctx, method, path, body)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if out != nil && json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out) != nil {
		return errors.New("Invalid OpenCode response")
	}
	return nil
}
func (o *openCodeConnection) open(s result) (string, error) {
	if err := o.detectVersion(); err != nil {
		return "", err
	}
	if o.v2 {
		id, err := o.openV2(s)
		if err == nil {
			s["providerCommands"] = o.listCommands()
		}
		return id, err
	}
	id := str(object(s["persistence"])["sessionId"])
	path := "/session"
	var body result
	if id == "" {
		body = result{"permission": []result{{"permission": "*", "pattern": "*", "action": "ask"}}}
	} else {
		if !openCodeID.MatchString(id) {
			return "", errors.New("Invalid OpenCode session")
		}
		path += "/" + id
	}
	var session result
	if e := o.call(path, body, &session); e != nil {
		return "", e
	}
	if !openCodeID.MatchString(str(session["id"])) || session["directory"] != o.cwd || id != "" && session["id"] != id {
		return "", errors.New("OpenCode session mismatch")
	}
	o.id = str(session["id"])
	o.promptOptions = result{}
	if o.instructions != "" {
		o.promptOptions["system"] = o.instructions
	}
	if value := str(s["model"]); value != "" {
		provider, model, ok := strings.Cut(value, "/")
		if !ok {
			provider, model = "opencode", value
		}
		o.promptOptions["model"] = result{"providerID": provider, "modelID": model}
	}
	if s["currentModeId"] != nil {
		o.promptOptions["agent"] = s["currentModeId"]
	}
	if s["thinkingOptionId"] != nil {
		o.promptOptions["variant"] = s["thinkingOptionId"]
	}
	s["providerCommands"] = o.listCommands()
	return o.id, nil
}
func (o *openCodeConnection) prompt(blocks []result, userBlock int) (result, error) {
	if o.v2 {
		return o.promptV2(blocks, userBlock)
	}
	if userBlock == 0 && len(blocks) == 1 && blocks[0]["type"] == "text" {
		if name, args, ok := o.commandInput(str(blocks[0]["text"])); ok {
			return o.runCommand(name, args)
		}
	}
	for i, b := range blocks {
		if b["type"] == "image" {
			mime := str(b["mimeType"])
			blocks[i] = result{"type": "file", "mime": mime, "url": "data:" + mime + ";base64," + str(b["data"])}
		}
	}
	data := combineProvider(o.promptOptions, result{"parts": blocks})
	if e := o.call("/session/"+o.id+"/prompt_async", data, nil); e != nil {
		return nil, e
	}
	return result{"turn": result{"id": newAgentID()}}, nil
}

func (c *codexProcess) subscribeOpenCode() error {
	o := c.openCode
	if err := o.bindTools(); err != nil {
		return err
	}
	path := "/event"
	if o.v2 {
		path = "/api/event"
	}
	resp, e := o.requestMethod(o.ctx, http.MethodGet, path, nil)
	if e != nil {
		return e
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		return errors.New("Expected OpenCode event stream")
	}
	c.done = make(chan struct{})
	toolsDone := make(chan struct{})
	go c.pollOpenCodeTools(toolsDone)
	controls := make(chan struct{})
	go func() {
		defer close(controls)
		for {
			select {
			case <-o.ctx.Done():
				return
			case frame := <-c.send:
				method := "POST"
				if frame["deleteForm"] == true {
					method = "DELETE"
				}
				if err := o.callMethod(method, str(frame["path"]), object(frame["body"]), nil); err != nil {
					c.cancel()
					return
				}
			}
		}
	}()
	go func() {
		defer close(c.done)
		defer func() { <-controls }()
		defer close(c.messages)
		defer func() { <-toolsDone }()
		defer c.cancel()
		defer resp.Body.Close()
		scan := bufio.NewScanner(resp.Body)
		scan.Buffer(make([]byte, 65536), 16<<20)
		for scan.Scan() {
			data, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			var event result
			if json.Unmarshal([]byte(data), &event) != nil {
				return
			}
			p := object(event["properties"])
			if o.v2 {
				p = object(event["data"])
			}
			id := str(p["sessionID"])
			if o.v2 && event["type"] == "form.created" {
				id = str(object(p["form"])["sessionID"])
			}
			if id == "" {
				id = str(object(p["info"])["sessionID"])
			}
			if id != o.id {
				continue
			}
			select {
			case c.messages <- codexMessage{Method: str(event["type"]), Params: p}:
			case <-o.ctx.Done():
				return
			}
		}
	}()
	return nil
}

func (r *agentRun) acceptOpenCode(m codexMessage) bool {
	if m.sessionTool {
		return r.openCodeTool(m.Params)
	}
	o, p := r.client.openCode, m.Params
	if o.v2 {
		return r.acceptOpenCodeV2(m.Method, p)
	}
	switch m.Method {
	case "permission.asked", "question.asked":
		if !openCodeID.MatchString(str(p["id"])) {
			r.fail("Invalid OpenCode permission")
			return true
		}
		if m.Method == "question.asked" {
			var questions []any
			for _, item := range array(p["questions"]) {
				q := object(item)
				options := array(q["options"])
				if options == nil {
					options = []any{}
				}
				form := result{"header": q["header"], "question": q["question"], "options": options, "allowOther": true}
				if q["multiple"] == true {
					form["multiSelect"] = true
				}
				questions = append(questions, form)
			}
			return r.nativePermission(str(p["id"]), "Question", result{}, questions, "question")
		}
		return r.nativePermission(str(p["id"]), str(p["permission"]), result{"patterns": p["patterns"], "metadata": p["metadata"]}, nil, "permission")
	case "session.error":
		r.fail("OpenCode session failed")
		return true
	case "session.idle":
		return r.nativeEnd("completed")
	case "message.updated":
		info := object(p["info"])
		o.roles[str(info["id"])] = str(info["role"])
	case "message.part.updated":
		part := object(p["part"])
		if o.roles[str(part["messageID"])] != "assistant" {
			return false
		}
		id := str(part["id"])
		kind := str(part["type"])
		if kind == "tool" {
			state := object(part["state"])
			status := "running"
			output := state["output"]
			switch state["status"] {
			case "completed":
				status = "completed"
			case "error":
				status = "failed"
				output = state["error"]
			}
			return r.nativeTool(str(part["callID"]), str(part["tool"]), state["input"], output, status)
		}
		if kind == "text" || kind == "reasoning" {
			text := str(part["text"])
			prev := o.parts[id]
			o.parts[id] = text
			if strings.HasPrefix(text, prev) {
				return r.nativePart(id, text[len(prev):], kind == "reasoning")
			}
		}
	case "message.part.delta":
		if o.roles[str(p["messageID"])] == "assistant" && p["field"] == "text" {
			id := str(p["partID"])
			o.parts[id] += str(p["delta"])
			return r.nativePart(id, str(p["delta"]), false)
		}
	}
	return false
}
