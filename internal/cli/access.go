package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
)

func runAccess(args []string, stdout, stderr io.Writer, globalHost *string) int {
	fs := flag.NewFlagSet("access", flag.ContinueOnError)
	var addr, pin string
	single := func(dst *string) func(string) error {
		return func(value string) error {
			if *dst != "" || strings.TrimSpace(value) == "" {
				return errors.New("empty or repeated selector")
			}
			*dst = value
			return nil
		}
	}
	fs.Func("addr", "Host address", single(&addr))
	fs.Func("host", "Host address", single(&addr))
	fs.Func("server-id", "expected Host ID", single(&pin))
	asJSON := fs.Bool("json", false, "JSON output")
	yes := fs.Bool("yes", false, "confirm the change")
	var id string
	fail := func(code, message string) int {
		if *asJSON {
			_ = writeJSON(stdout, map[string]any{"serverId": id, "code": code, "error": message})
		} else {
			fmt.Fprintf(stderr, "access: %s: %s\n", code, message)
		}
		return 1
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, accessUsage)
		return 0
	}
	if globalHost != nil {
		args = append([]string{args[0], "--host=" + *globalHost}, args[1:]...)
	}
	var account, device, role string
	var expires time.Duration
	if args[0] == "invite" {
		fs.Func("account", "new account name", single(&account))
		fs.Func("add-device", "existing account ID", single(&device))
		fs.Func("role", "collaborator or owner", single(&role))
		fs.DurationVar(&expires, "expires", 24*time.Hour, "invite lifetime")
	}
	parseErr := parseInterspersedChiefFlags(fs, args[1:])
	if errors.Is(parseErr, flag.ErrHelp) {
		fmt.Fprintln(stdout, accessUsage)
		return 0
	}
	if parseErr != nil || fs.NArg() != 0 && args[0] != "revoke" {
		*asJSON = *asJSON || slices.Contains(args, "--json")
		return fail("invalid_input", "Check access arguments with access --help")
	}
	op, req, err := accessRequest(args[0], fs.Args(), account, device, role, expires)
	if err != nil {
		return fail("invalid_input", err.Error())
	}
	if args[0] != "status" && args[0] != "ls" && !*yes {
		return fail("confirmation_required", "Pass --yes to confirm this access change")
	}
	req["type"] = op + ".request"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		var refusal *rpcError
		if errors.As(err, &refusal) {
			return fail(refusal.code, "Host rejected the connection")
		}
		return fail("connection_failed", "Could not connect to Host")
	}
	defer ws.CloseNow()
	defer serverInfoByConn.Delete(ws)
	id, _ = serverInfoFor(ws)["serverId"].(string)
	if id == "" || (pin != "" && pin != id) {
		return fail("host_mismatch", "Check the selected Host ID")
	}
	var result map[string]any
	// A failed write may have reached the daemon. Never retry a mutation automatically.
	if err = sendSessionReq(ctx, ws, req); err == nil {
		result, err = waitSessionResp(ctx, ws, op+".response", "")
	}
	if err != nil {
		var refusal *rpcError
		if errors.As(err, &refusal) {
			if refusal.code == "handler_error" {
				return fail(refusal.code, "Host could not complete the access request")
			}
			return fail(refusal.code, refusal.Error())
		}
		// The session authorization gate sends status.error before access RPC dispatch.
		if err.Error() == "Permission denied for "+op+".request" {
			return fail("permission_denied", err.Error())
		}
		if args[0] == "status" || args[0] == "ls" {
			return fail("connection_failed", "Could not read access information")
		}
		return fail("delivery_unknown", "Check access status or access ls before retrying")
	}
	if result == nil || result["requestId"] != req["requestId"] {
		return fail("delivery_unknown", "Missing matching access receipt")
	}
	if args[0] == "revoke" && result["revoked"] != true {
		return fail("not_found", "No active entry for that ID. Check access ls")
	}
	token, _ := result["token"].(string)
	redactAccessResult(result)
	result["serverId"] = id
	if *asJSON {
		if writeJSON(stdout, result) != nil {
			return 1
		}
	} else if token != "" {
		fmt.Fprintln(stdout, token)
	} else {
		printAccess(stdout, args[0], result)
	}
	return 0
}

func accessRequest(verb string, args []string, account, device, role string, expires time.Duration) (string, map[string]any, error) {
	op := "access.policy.set"
	req := map[string]any{"requestId": "cli_access"}
	switch verb {
	case "status":
		op = "access.status.get"
	case "ls":
		op = "access.accounts.list"
	case "revoke":
		if len(args) != 1 {
			return "", nil, errors.New("Specify one ID from access ls")
		}
		target := args[0]
		var kind string
		switch {
		case target == "owner" || strings.HasPrefix(target, "acc_"):
			kind = "account"
		case strings.HasPrefix(target, "inv_"):
			kind = "invitation"
		case strings.HasPrefix(target, "cred_"):
			kind = "credential"
		default:
			return "", nil, errors.New("Use an account, device or invite ID from access ls")
		}
		op = "access." + kind + ".revoke"
		req[kind+"Id"] = target
	case "invite":
		op = "access.invitation.create"
		account = strings.TrimSpace(account)
		if (account == "") == (device == "") || expires.Milliseconds() < 1 {
			return "", nil, errors.New("Specify --account NAME or --add-device ID and a positive lifetime")
		}
		req["expiresInMs"] = expires.Milliseconds()
		if device != "" {
			if role != "" {
				return "", nil, errors.New("--role requires a new account")
			}
			req["targetKind"] = "existing_account"
			req["targetAccountId"] = device
		} else {
			req["targetKind"] = "new_account"
			req["targetLabel"] = account
			switch role {
			case "", "collaborator":
				// Match the protocol collaborator preset. Only the daemon may authorize the grant.
				req["targetPermissions"] = []string{"daemon.read", "workspace.read", "workspace.write", "workspace.manage", "automation.manage"}
			case "owner":
				req["targetPermissions"] = authz.OwnerPermissions()
			default:
				return "", nil, errors.New("Choose collaborator or owner")
			}
		}
	case "enable":
		req["mode"] = "protected"
	case "disable":
		req["mode"] = "open"
	case "require-relay-invites":
		req["relayRequiresAuth"] = true
	default:
		return "", nil, errors.New("Unknown access command")
	}

	return op, req, nil
}

const accessUsage = `byspace access <command> [--host ADDRESS | --addr ADDRESS] [--server-id ID] [--json]
  status                    Show current account and access policy
  ls                        List visible accounts, devices and pending invitations
  enable --yes              Require authentication
  disable --yes             Open direct access when no password is set
  require-relay-invites --yes  Require Relay authentication permanently
  invite --yes (--account NAME [--role collaborator|owner] | --add-device ACCOUNT_ID) [--expires 24h]
                            Prints a single-use token. JSON omits the token.
  revoke ID --yes           Revoke one account, device or invitation from ls`

func printAccess(w io.Writer, verb string, r map[string]any) {
	fmt.Fprintln(w, "Host", r["serverId"])
	switch verb {
	case "ls":
		accounts, _ := r["accounts"].([]any)
		for _, item := range accounts {
			a, _ := item.(map[string]any)
			fmt.Fprintf(w, "Account %v %q\n", a["id"], a["label"])
			devices, _ := a["credentials"].([]any)
			for _, entry := range devices {
				d, _ := entry.(map[string]any)
				fmt.Fprintf(w, "  Device %v %q\n", d["id"], d["label"])
			}
		}
		invites, _ := r["invitations"].([]any)
		for _, item := range invites {
			inv, _ := item.(map[string]any)
			fmt.Fprintf(w, "Invite %v %q expires %v\n", inv["id"], inv["targetLabel"], inv["expiresAt"])
		}
	case "revoke":
		for _, key := range []string{"accountId", "credentialId", "invitationId"} {
			if id, ok := r[key]; ok {
				fmt.Fprintln(w, "Revoked", id)
			}
		}
	default:
		if a, ok := r["currentAccount"].(map[string]any); ok {
			fmt.Fprintf(w, "Account %v %q %v\n", a["id"], a["label"], a["permissions"])
		}
		policy, _ := r["policy"].(map[string]any)
		fmt.Fprintf(w, "Access %v, Relay authentication required %v\n", policy["mode"], policy["relayRequiresAuth"])
	}
}

func redactAccessResult(result map[string]any) {
	if accounts, ok := result["accounts"].([]any); ok {
		for _, raw := range accounts {
			account, _ := raw.(map[string]any)
			delete(account, "metadata")
			devices, _ := account["credentials"].([]any)
			for _, entry := range devices {
				device, _ := entry.(map[string]any)
				delete(device, "publicKeyB64")
			}
		}
	}
	delete(result, "requestId")
	delete(result, "token")
}
