package daemon

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed opencode_tools.mjs
var openCodeModule []byte

// Only provision our own short-lived package for a server we launch. Leave
// the user's config directory and any external OpenCode servers untouched.
func installOpenCodeTools(home, content string) (string, func(), error) {
	dir, err := os.MkdirTemp(home, "byspace-session-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	manifest := []byte(`{"name":"byspace-session","private":true,"type":"module","exports":{"./server":"./server.js",".":"./legacy.js"}}`)
	for name, data := range map[string][]byte{"package.json": manifest, "server.js": openCodeModule, "legacy.js": []byte("export default async function(){return {}}")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	path := filepath.ToSlash(dir)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	var cfg map[string]json.RawMessage
	if json.Unmarshal([]byte(content), &cfg) != nil || cfg == nil {
		cleanup()
		return "", nil, errors.New("Invalid OpenCode configuration")
	}
	cfg["plugin"], _ = json.Marshal([]string{u.String()})
	data, err := json.Marshal(cfg)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return string(data), cleanup, nil
}

const toolRPC = "/api/rpc/byspace.session/"

func (o *openCodeConnection) toolBody(input result) result {
	input["sessionID"], input["binding"] = o.id, o.binding
	return result{"input": input}
}

func (o *openCodeConnection) bindTools() error {
	if !o.v2 || o.release == nil || len(o.sessionTools) == 0 {
		return nil
	}
	o.binding, o.dispatch = newAgentID(), newAgentID()
	body := o.toolBody(result{"tools": o.sessionTools, "dispatch": o.dispatch})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var reply struct{ Output result }
		err := o.call(toolRPC+"bind", body, &reply)
		if err == nil && reply.Output["ok"] == true {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("OpenCode did not register BySpace session tools")
		}
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (o *openCodeConnection) unbindTools() {
	if o.binding == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := o.requestMethod(ctx, "POST", toolRPC+"unbind", o.toolBody(result{}))
	if err == nil {
		resp.Body.Close()
	}
}

func (c *codexProcess) pollOpenCodeTools(done chan struct{}) {
	defer close(done)
	o := c.openCode
	if o.binding == "" {
		return
	}
	for {
		var reply struct{ Output struct{ Calls []result } }
		if o.call(toolRPC+"poll", o.toolBody(result{}), &reply) != nil || reply.Output.Calls == nil {
			c.cancel()
			return
		}
		for _, call := range reply.Output.Calls {
			select {
			case c.messages <- codexMessage{sessionTool: true, Params: call}:
			case <-o.ctx.Done():
				return
			}
		}
	}
}

func (r *agentRun) openCodeTool(p result) bool {
	id := str(p["id"])
	if p["cancel"] == true {
		return r.cancelSessionTool(id)
	}
	return r.nativeSessionTool(id, id, str(p["name"]), object(p["args"]))
}

func (r *agentRun) openCodeToolResult(id json.RawMessage, reply result) bool {
	o := r.client.openCode
	body := o.toolBody(result{"id": id, "content": nativeToolContent(reply), "isError": reply["success"] != true})
	return r.writeNative(result{"path": toolRPC + "reply", "body": body})
}
