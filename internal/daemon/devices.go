package daemon

import (
	"net"
	"slices"
	"strings"
	"unicode"
)

type clientInfo struct {
	Name, Platform, AppKind, OSName, OSVersion, DeviceModel, BrowserName string
}

func display(s string) any {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if s == "" {
		return nil
	}
	runes := []rune(s)
	return string(runes[:min(128, len(runes))])
}

func (a *access) clients(caller *peer, internal bool) []result {
	peers := []*peer{}
	for p := range a.peers {
		if !internal && (p.clientType == "cli" || p.clientType == "mcp") {
			continue
		}
		peers = append(peers, p)
	}
	slices.SortFunc(peers, func(x, y *peer) int { return x.connected.Compare(y.connected) })
	list := make([]result, 0, len(peers))
	for _, p := range peers {
		who := a.caller(p)
		ip := sourceIP(p.ws.RemoteAddr().String())
		transport := "direct"
		if net.ParseIP(ip).IsLoopback() {
			transport = "local"
		}
		source := "direct"
		var remote any = ip
		if p.ws.link != nil {
			transport = "relay"
			source = "relay"
			remote = nil
		}
		method := "device_key"
		if p.credential == "" {
			method = "password"
		}
		if p.private {
			transport = "local"
			method = "local"
		}
		c := p.info
		list = append(list, result{
			"sessionId": p.id, "principalId": p.account, "accountId": p.account, "accountLabel": who.Label,
			"credentialId": display(p.credential), "isCurrentSession": caller == p,
			"clientType": p.clientType, "name": display(c.Name), "platform": display(c.Platform),
			"appVersion": display(p.version), "appKind": display(c.AppKind), "osName": display(c.OSName),
			"osVersion": display(c.OSVersion), "browserName": display(c.BrowserName), "deviceModel": display(c.DeviceModel),
			"transport": transport, "remoteIp": remote, "ipSource": source, "authMethod": method,
			"connectedAt": p.connected, "socketCount": 1, "permissions": who.Permissions,
		})
	}
	return list
}

func (a *access) clientsChanged() {
	for p := range a.peers {
		if !a.caller(p).can("access.manage") {
			continue
		}
		for id, topic := range p.subscriptions {
			if topic == "clients" || topic == "clients.all" {
				p.emit("daemon.clients.changed", result{"subscriptionId": id, "sessions": a.clients(p, topic == "clients.all")})
			}
		}
	}
}
