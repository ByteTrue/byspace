package server

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

const (
	subscriptionInput    = `{"type":"object","additionalProperties":false,"properties":{"serverId":{"type":"string","minLength":1},"agentId":{"type":"string","minLength":1}},"required":["agentId"]}`
	changeInput          = `{"type":"object","additionalProperties":false,"properties":{"url":{"type":"string","minLength":1}},"required":["url"]}`
	subscriptionItem     = `{"type":"object","additionalProperties":false,"properties":{"serverId":{"type":"string","minLength":1},"agentId":{"type":"string"},"createdAt":{"type":"string"},"boundToParent":{"type":"boolean"}},"required":["agentId","createdAt","boundToParent"]}`
	subscriptionOutput   = `{"type":"object","additionalProperties":false,"properties":{"subscription":` + subscriptionItem + `,"targetStatus":{"type":"string"},"targetWaitingOn":{"type":"integer","description":"Local dependency count. Remote Hosts report one busy or zero idle."},"guidance":{"type":"string"}},"required":["subscription","targetStatus","targetWaitingOn","guidance"]}`
	subscriptionList     = `{"type":"object","additionalProperties":false,"properties":{"subscriptions":{"type":"array","items":` + subscriptionItem + `}},"required":["subscriptions"]}`
	unsubscribeOutput    = `{"type":"object","additionalProperties":false,"properties":{"serverId":{"type":"string","minLength":1},"unsubscribed":{"type":"boolean"},"agentId":{"type":"string"}},"required":["unsubscribed","agentId"]}`
	watchOutput          = `{"type":"object","additionalProperties":false,"properties":{"url":{"type":"string"},"state":{"type":"string"},"checks":{"type":"string"},"subscribed":{"type":"boolean"},"stale":{"type":"boolean"}},"required":["url","state","checks","subscribed","stale"]}`
	unwatchOutput        = `{"type":"object","additionalProperties":false,"properties":{"url":{"type":"string"},"removed":{"type":"boolean"}},"required":["url","removed"]}`
	subscriptionGuidance = "You will receive settlement reports. Call unsubscribe_agent to stop them."
)

var mcpSubscriptionTools = []mcpToolDefinition{
	{"subscribe_agent", "Subscribe to agent", "Receive durable settlement reports from an exact Agent ID. Supply serverId to select one connected remote Host.", "workspace.write", false, subscriptionInput, subscriptionOutput},
	{"unsubscribe_agent", "Unsubscribe from agent", "Stop reports from the exact Agent on the selected Host.", "workspace.write", false, subscriptionInput, unsubscribeOutput},
	{"list_agent_subscriptions", "List agent subscriptions", "List your local and authorized remote Agent subscriptions.", "workspace.write", true, mcpNoInputSchema, subscriptionList},
	{"subscribe_change_request", "Watch change request", "Watch a pull or merge request in your checkout after this turn.", "workspace.write", false, changeInput, watchOutput},
	{"unsubscribe_change_request", "Stop watching change request", "Discard your unsent updates for this change request.", "workspace.write", false, changeInput, unwatchOutput},
}

// Keep the live token check separate from the persisted owner identity.
// No caller ID, checkout, session or authority comes from tool arguments.
func (s *Server) subscriptionCaller(ctx context.Context, op string) (*store.AgentRecord, queueSender, func() bool, error) {
	id := mcpCallerAgentIDFromContext(ctx)
	grant, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
	rec := s.subscriptionAgent(id)
	current := func() bool {
		if rec == nil || ctx.Err() != nil || id == "" || (grant.actor != "" && grant.actor != id) || grant.mcpAllows == nil || !grant.mcpAllows(op) {
			return false
		}
		if snap, ok := s.snapshotAgentRuntime(id); ok && snap.agentRecord.CreatedAt != rec.CreatedAt {
			return false
		}
		live := s.subscriptionAgent(id)
		return live != nil && live.CreatedAt == rec.CreatedAt && live.Cwd == rec.Cwd && live.WorkspaceID == rec.WorkspaceID
	}
	if !current() {
		return nil, queueSender{}, nil, errSubscriptionUnavailable
	}
	sender := queueSender{AccountID: "agent:" + id, Method: "agent_credential", WorkspaceID: rec.WorkspaceID, Cwd: rec.Cwd}
	return rec, sender, current, nil
}

func (s *Server) mcpSubscriptionChange(ctx context.Context, id, action string) (bool, error) {
	defer s.beginSubscriptionCommit()()
	caller, sender, current, err := s.subscriptionCaller(ctx, "agent.subscription.update.request")
	if err != nil {
		return false, err
	}
	target := s.subscriptionAgent(id)
	if target == nil || id == caller.ID {
		return false, errSubscriptionUnavailable
	}
	if action == "remove" {
		active, err := s.commitSubscription(ctx, caller, target, sender, "get", current)
		if err != nil || !active {
			return false, err
		}
		_, err = s.commitSubscription(ctx, caller, target, sender, action, current)
		return err == nil, err
	}
	return s.commitSubscription(ctx, caller, target, sender, action, current)
}

func (r *mcpServerRuntime) mcpSubscription(ctx context.Context, name string, input map[string]any) (map[string]any, error) {
	s := r.s
	if name == "subscribe_change_request" || name == "unsubscribe_change_request" {
		return s.mcpChangeWatch(ctx, mcpStringField(input, "url"), name == "subscribe_change_request")
	}
	id := mcpStringField(input, "agentId")
	if server, explicit := input["serverId"]; explicit {
		host, _ := server.(string)
		return s.mcpRemoteSubscription(ctx, name, host, id)
	}
	if name == "unsubscribe_agent" {
		removed, err := s.mcpSubscriptionChange(ctx, id, "remove")
		if err != nil {
			return nil, err
		}
		return map[string]any{"agentId": id, "unsubscribed": removed}, nil
	}
	if name == "subscribe_agent" {
		if _, err := s.mcpSubscriptionChange(ctx, id, "add"); err != nil {
			return nil, err
		}
	}
	caller, _, current, err := s.subscriptionCaller(ctx, "agent.subscription.update.request")
	if err != nil {
		return nil, err
	}
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return nil, err
	}
	g, err := s.finishGraph(rows)
	if err != nil {
		return nil, err
	}
	created := map[string]string{}
	for _, row := range rows {
		if row.Remote == nil && row.Caller == caller.ID && !row.BoundParent {
			created[row.Target] = row.CreatedAt
		}
	}
	list := []map[string]any{}
	for _, edge := range g.edges[caller.ID] {
		target, ok := g.agents[edge.target]
		if !ok {
			continue
		}
		stamp, explicit := created[target.ID]
		item := map[string]any{"agentId": target.ID, "createdAt": cmp.Or(stamp, target.CreatedAt), "boundToParent": !explicit}
		if name == "subscribe_agent" && target.ID == id {
			waiting := g.inspect(id, "").count
			if !current() {
				return nil, errSubscriptionUnavailable
			}
			return map[string]any{"subscription": item, "targetStatus": target.LastStatus, "targetWaitingOn": waiting, "guidance": subscriptionGuidance}, nil
		}
		list = append(list, item)
	}
	if name != "list_agent_subscriptions" {
		return nil, errSubscriptionUnavailable
	}
	list = s.appendRemoteSubscriptions(ctx, caller, rows, list)
	if !current() {
		return nil, errSubscriptionUnavailable
	}
	slices.SortFunc(list, func(a, b map[string]any) int {
		return cmp.Or(strings.Compare(mcpStringField(a, "serverId"), mcpStringField(b, "serverId")), strings.Compare(mcpStringField(a, "agentId"), mcpStringField(b, "agentId")))
	})
	return map[string]any{"subscriptions": list}, nil
}

func (s *Server) mcpChangeWatch(ctx context.Context, url string, enabled bool) (map[string]any, error) {
	caller, sender, current, err := s.subscriptionCaller(ctx, "agent.change_watch.set.request")
	if err != nil {
		return nil, err
	}
	number, err := strconv.Atoi(url[strings.LastIndexByte(url, '/')+1:])
	if err != nil || number <= 0 {
		return nil, errChangeUnavailable
	}
	target, err := changeTarget(ctx, caller.Cwd, number)
	if err != nil || target != url {
		return nil, errChangeUnavailable
	}
	sender.WatchAgentCreated = caller.CreatedAt

	registration, err := s.commitChangeWatch(ctx, *caller, target, number, enabled, sender, current)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return map[string]any{"url": target, "removed": registration.removed}, nil
	}
	return map[string]any{"url": target, "state": registration.baseline.State, "checks": registration.baseline.Checks, "subscribed": true, "stale": registration.cached}, nil
}

// A rejected initial prompt discards the newly created Agent. Remove
// only its own attachment preference, under the same journal serializer.
func (s *Server) discardCreationSubscription(caller string, child store.AgentRecord) error {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return err
	}
	n := len(rows)
	rows = slices.DeleteFunc(rows, func(row store.AgentSubscription) bool {
		return row.Remote == nil && row.Caller == caller && row.Target == child.ID && row.TargetCreated == child.CreatedAt
	})
	if n == len(rows) {
		return nil
	}
	return s.store.SaveAgentSubscriptions(rows)
}
