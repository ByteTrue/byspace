package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeHistory(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude", "opencode")
	if err := os.WriteFile(filepath.Join(filepath.Dir(f.home), "expect-host-home"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	cwd := w["workspaceDirectory"].(string)
	for _, provider := range []string{"pi", "omp", "claude", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			handle := "b0d60bcf-823c-403e-b8d8-2ca5918ca320"
			var transcript string
			if provider != "opencode" {
				root := filepath.Join(filepath.Dir(f.home), "."+provider, "agent", "sessions", "local")
				if provider == "claude" {
					root = filepath.Join(filepath.Dir(f.home), ".claude", "projects", "local")
				}
				if err := os.MkdirAll(root, 0700); err != nil {
					t.Fatal(err)
				}
				for _, dir := range []string{cwd, cwd + "-other"} {
					id := handle
					if dir == cwd {
						transcript = filepath.Join(root, id+".jsonl")
					}
					if dir != cwd {
						id = "206de4b8-ab74-42f2-a497-9b83d889366b"
					}
					file, e := os.Create(filepath.Join(root, id+".jsonl"))
					if e != nil {
						t.Fatal(e)
					}
					enc := json.NewEncoder(file)
					if provider != "claude" {
						enc.Encode(record{"type": "session", "id": id, "cwd": dir})
					}
					if provider == "pi" {
						enc.Encode(record{"type": "model_change", "id": "choice", "provider": "local", "modelId": "old"})
						enc.Encode(record{"type": "thinking_level_change", "id": "level", "parentId": "choice", "thinkingLevel": "medium"})
					} else if provider == "omp" {
						enc.Encode(record{"type": "title", "title": "OMP title"})
						enc.Encode(record{"type": "model_change", "id": "level", "model": "local/omp"})
					} else if provider == "claude" {
						enc.Encode(record{"type": "custom-title", "customTitle": "Claude rename"})
						enc.Encode(record{"type": "ai-title", "aiTitle": "Ignore this"})
					}
					for i, role := range []string{"user", "assistant"} {
						msg := record{"role": role, "content": []record{{"type": "text", "text": role}}}
						if provider == "claude" {
							enc.Encode(record{"type": role, "sessionId": id, "cwd": dir, "message": msg})
						} else {
							var parent any
							if i == 1 {
								parent = "user"
								if provider == "pi" {
									msg["provider"], msg["model"] = "local", "new"
								}
							} else if provider == "pi" || provider == "omp" {
								parent = "level"
							}
							enc.Encode(record{"type": "message", "id": role, "parentId": parent, "message": msg})
						}
					}
					file.Close()
				}
			} else {
				handle = "ses_past"
			}
			req := record{"type": "fetch_recent_provider_sessions_request", "providers": []string{provider}, "cwd": cwd}
			listed := rpc(t, c, req, "fetch_recent_provider_sessions_response")
			if len(listed["entries"].([]any)) != 1 || listed["entries"].([]any)[0].(record)["providerHandleId"] != handle {
				t.Fatal(listed)
			}
			if provider == "opencode" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(f.home), "history-cwd"), []byte(cwd), 0600); err != nil {
					t.Fatal(err)
				}
			}
			all := rpc(t, c, record{"type": "fetch_recent_provider_sessions_request", "providers": []string{provider}}, "fetch_recent_provider_sessions_response")
			if rows := all["entries"].([]any); len(rows) != 1 || rows[0].(record)["providerHandleId"] != handle || rows[0].(record)["cwd"] != cwd {
				t.Fatal("new workspace must list only active directories", all)
			}
			copyID := provider + "-copy"
			copyCfg := record{"extends": provider, "label": "Copy", "enabled": true}
			rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{copyID: copyCfg}}}, "set_daemon_config_response")
			req["providers"] = []string{copyID}
			copyList := rpc(t, c, req, "fetch_recent_provider_sessions_response")
			if entries := copyList["entries"].([]any); len(entries) != 1 || entries[0].(record)["providerHandleId"] != handle || entries[0].(record)["providerId"] != copyID {
				t.Fatal("unconfigured copy lost CLI history", copyList)
			}
			if rows, _ := f.ok("provider", "models", copyID)["models"].([]any); len(rows) == 0 {
				t.Fatal(copyID, "no models")
			}
			if provider == "opencode" || provider == "claude" {
				if err := f.cmd("provider", "login", copyID).Run(); err != nil {
					t.Fatal(copyID, err)
				}
			}
			imp := record{"type": "import_agent_request", "providerId": provider, "workspaceId": w["id"], "cwd": cwd, "providerHandleId": "206de4b8-ab74-42f2-a497-9b83d889366b"}
			if out := rpc(t, c, imp, "status"); out["status"] != "agent_create_failed" {
				t.Fatal(out)
			}
			imp["providerHandleId"] = handle
			imp["newWorkspace"] = true
			if out := rpc(t, c, imp, "status"); out["status"] != "agent_create_failed" {
				t.Fatal("conflicting workspace targets", out)
			}
			delete(imp, "workspaceId")
			imp["cwd"] = filepath.ToSlash(cwd)
			out := rpc(t, c, imp, "status")
			if out["status"] != "agent_resumed" || out["timelineSize"] != float64(2) {
				t.Fatal(out)
			}
			agent := out["agent"].(record)
			if provider == "omp" && (agent["title"] != "OMP title" || agent["model"] != "local/omp") || provider == "claude" && agent["title"] != "Claude rename" || provider == "opencode" && agent["title"] != "Previous" {
				t.Fatal("lost imported configuration", provider, agent["title"], agent["model"])
			}
			if provider == "pi" && (agent["model"] != "local/new" || agent["thinkingOptionId"] != "medium") {
				t.Fatal("lost Pi settings", agent["model"], agent["thinkingOptionId"])
			}
			if id, _ := agent["workspaceId"].(string); id == "" || id == w["id"] || agent["cwd"] != cwd {
				t.Fatal("expected fresh workspace in original directory", agent)
			}
			if out := rpc(t, c, imp, "status"); out["status"] != "agent_create_failed" {
				t.Fatal(out)
			}
			refresh := record{"type": "refresh_agent_request", "agentId": agent["id"]}
			if got := rpc(t, c, refresh, "status"); got["historyDiverged"] != false || got["timelineSize"] != float64(2) {
				t.Fatal(got)
			}
			if transcript != "" {
				file, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					t.Fatal(err)
				}
				parent := "assistant"
				for _, role := range []string{"user", "assistant"} {
					msg := record{"role": role, "content": "external " + role}
					row := record{"type": "message", "id": "other-" + role, "parentId": parent, "message": msg}
					if provider == "claude" {
						row = record{"type": role, "sessionId": handle, "cwd": cwd, "message": msg}
					}
					if err := json.NewEncoder(file).Encode(row); err != nil {
						t.Fatal(err)
					}
					parent = "other-" + role
				}
				file.Close()
				rpc(t, c, record{"type": "archive_agent_request", "agentId": agent["id"]}, "agent_archived")
				restored := rpc(t, c, imp, "status")
				if restored["agentId"] != agent["id"] || restored["timelineSize"] != float64(4) || restored["agent"].(record)["workspaceId"] == agent["workspaceId"] {
					t.Fatal("archived import did not preserve identity, placement and external history", restored)
				}
				for i := 0; i < 2; i++ {
					if got := rpc(t, c, refresh, "status"); got["historyDiverged"] != false || got["timelineSize"] != float64(4) {
						t.Fatal(got)
					}
				}
				if err := os.WriteFile(transcript, nil, 0600); err != nil {
					t.Fatal(err)
				}
				rpc(t, c, refresh, "rpc_error")
				rows := rpc(t, c, record{"type": "fetch_agent_timeline_request", "agentId": agent["id"]}, "fetch_agent_timeline_response")["entries"].([]any)
				if len(rows) != 4 || rows[3].(record)["item"].(record)["text"] != "external assistant" {
					t.Fatal(rows)
				}
			}
		})
	}
}
