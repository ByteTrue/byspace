package cli

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
)

func access(ctx context.Context, o options) (result, error) {
	bad := errors.New("INVALID_OPTIONS: invalid access arguments")
	if len(o.args) < 1 || (len(o.args) != 1 && o.args[0] != "revoke") {
		return nil, bad
	}
	var r daemon.AccessRequest
	cmd := o.args[0]
	kind := "invitation"
	role := o.access["--role"]
	switch cmd {
	case "disable":
		return nil, errors.New("AUTH_REQUIRED: BySpace always requires sign-in")
	case "status", "enable", "require-relay-invites":
		r.Type = "access.status.get.request"
	case "ls":
		r.Type = "access.accounts.list.request"
	case "invite":
		r.Type = "access.invitation.create.request"
		r.TargetLabel = o.access["--account"]
		r.TargetAccountID = o.access["--add-device"]
		if (r.TargetLabel == "") == (r.TargetAccountID == "") {
			return nil, bad
		}
		if r.TargetAccountID != "" {
			if role != "" {
				return nil, bad
			}
			r.TargetKind = "existing_account"
		} else {
			r.TargetKind = "new_account"
			if role == "" {
				role = "collaborator"
			}
			r.TargetPermissions = daemon.Preset(role)
			if r.TargetPermissions == nil {
				return nil, bad
			}
		}
		if raw := o.access["--expires"]; raw != "" {
			factor := 1
			if strings.HasSuffix(raw, "d") {
				raw = strings.TrimSuffix(raw, "d") + "h"
				factor = 24
			}
			d, err := time.ParseDuration(raw)
			if err != nil || d < time.Millisecond || d > 30*24*time.Hour/time.Duration(factor) {
				return nil, bad
			}
			ms := d.Milliseconds() * int64(factor)
			r.ExpiresInMs = &ms
		}
	case "revoke":
		if len(o.args) != 2 {
			return nil, bad
		}
		switch {
		case strings.HasPrefix(o.args[1], "inv_"):
			r.InvitationID = o.args[1]
		case strings.HasPrefix(o.args[1], "acc_"):
			kind = "account"
			r.AccountID = o.args[1]
		case strings.HasPrefix(o.args[1], "cred_"):
			kind = "credential"
			r.CredentialID = o.args[1]
		default:
			return nil, bad
		}
		r.Type = "access." + kind + ".revoke.request"
	default:
		return nil, bad
	}
	out, err := daemon.Access(ctx, o.home, r)
	if err != nil {
		return nil, err
	}
	switch cmd {
	case "ls":
		for _, row := range out["accounts"].([]any) {
			acct := row.(result)
			acct["role"] = "collaborator"
			if slices.Contains(acct["permissions"].([]any), any("access.manage")) {
				acct["role"] = "owner"
			}
			devices := acct["credentials"].([]any)
			for j, device := range devices {
				d := device.(result)
				devices[j] = result{"id": d["id"], "label": d["label"], "clientType": d["clientType"], "lastUsedAt": d["lastUsedAt"]}
			}
			acct["devices"] = devices
			delete(acct, "createdAt")
			delete(acct, "avatarRevision")
			delete(acct, "credentials")
			delete(acct, "permissions")
		}
		invitations := out["invitations"].([]any)
		for j, inv := range invitations {
			i := inv.(result)
			target := i["targetLabel"]
			if target == nil {
				target = i["targetAccountId"]
			}
			invitations[j] = result{"id": i["id"], "kind": i["targetKind"], "target": target, "expiresAt": i["expiresAt"]}
		}
		return result{"accounts": out["accounts"], "invitations": invitations}, nil
	case "invite":
		i := out["invitation"].(result)
		target := result{"kind": r.TargetKind}
		if role != "" {
			target["label"], target["role"] = r.TargetLabel, role
		} else {
			target["accountId"] = r.TargetAccountID
		}
		links, _ := out["links"].(result)
		if links == nil {
			links = result{}
		}
		if addr, ok := out["listen"].(string); ok {
			host, port, _ := net.SplitHostPort(addr)
			if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() {
				// A loopback URI works only on this machine. Never present it as
				// a remote pairing link, even when issuing an invite for someone else.
				key := "direct"
				if ip.IsLoopback() {
					key = "local"
					// Both spellings share one invitation. A browser must connect
					// using the same host spelling as its page's Origin.
					if host == "127.0.0.1" {
						links["localIPv4"] = "tcp://" + addr + "?invite=" + out["token"].(string)
						addr = net.JoinHostPort("localhost", port)
					}
				}
				links[key] = "tcp://" + addr + "?invite=" + out["token"].(string)
			}
		}
		return result{"invitationId": i["id"], "token": out["token"], "expiresAt": i["expiresAt"], "target": target, "links": links, "offline": out["offline"]}, nil
	case "revoke":
		if out["revoked"] != true {
			return nil, errors.New("NOT_FOUND: no active " + kind)
		}
		return result{"id": o.args[1], "kind": kind, "revoked": true}, nil
	}
	p := out["policy"].(result)
	account := out["currentAccount"].(result)
	delete(account, "permissions")
	delete(account, "avatarRevision")
	p["account"], p["offline"] = account, out["offline"]
	return p, nil
}
