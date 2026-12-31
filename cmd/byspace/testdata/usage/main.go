// Offline protocol fixture. Reject unexpected methods, inherited accounts and model turns.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if os.Getenv("UNRELATED_BYSPACE_TEST") != "" || os.Getenv("HOME") != os.Getenv("USERPROFILE") {
		os.Exit(3)
	}
	args := strings.Join(os.Args[1:], " ")
	switch name {
	case "omp":
		if args != "usage --json" {
			os.Exit(4)
		}
		if _, err := os.Stat("accounts"); err == nil {
			fmt.Println(`{"reports":[],"accountsWithoutUsage":[{"provider":"test","type":"oauth","accountId":"one","usageAuthRejected":403},{"provider":"test","type":"oauth","accountId":"two","expires":1672531200000}]}`)
			return
		}
		if _, err := os.Stat("slow"); err == nil {
			time.Sleep(time.Minute)
		}
		fmt.Println(`{"reports":[{"provider":"test","metadata":{"accountId":"opaque"},"limits":[{"id":"limit","label":"Daily","amount":{"usedFraction":0.21},"window":{"durationMs":86400000,"resetsAt":1924992000000}}]}]}`)
		return
	case "agy":
		if args != "usage --output-format json" || os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" {
			os.Exit(4)
		}
		fmt.Println(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Daily","buckets":[{"id":"id","name":"Model","window":"weekly","remaining_fraction":0.75,"reset_time":"2031-01-01T00:00:00Z"}]}]}}}`)
		return
	case "codex":
		if args != "app-server" {
			os.Exit(4)
		}
	case "muse":
		if args != "serve" {
			os.Exit(4)
		}
	}
	dec := json.NewDecoder(os.Stdin)
	for {
		var req struct {
			Method string
			ID     any
			Params map[string]any
		}
		if dec.Decode(&req) != nil {
			return
		}
		out := "{}"
		switch req.Method {
		case "initialize":
			out = `{"schema":{"fingerprint":"test"}}`
		case "initialized":
			continue
		case "thread/start", "thread/resume":
			out = `{"thread":{"id":"usage-thread"}}`
		case "turn/start":
			fmt.Println(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":63,"windowDurationMins":300}}}}`)
			fmt.Printf("{\"id\":%v,\"result\":{\"turn\":{\"id\":\"usage-turn\"}}}\n", req.ID)
			fmt.Println(`{"method":"account/rateLimits/updated","params":{"accountId":"different","rateLimits":{"limitId":"codex","primary":{"usedPercent":99,"windowDurationMins":300}}}}`)
			fmt.Println(`{"method":"turn/completed","params":{"turn":{"id":"usage-turn","status":"completed"}}}`)
			continue
		case "account/read":
			if req.Params["refreshToken"] != false {
				os.Exit(5)
			}
			if _, err := os.Stat("fixture-signed-out"); err == nil {
				out = `{"account":null}`
				break
			}
			out = `{"account":{"type":"chatgpt","email":"synthetic@example.invalid"},"userId":"user1"}`
		case "account/rateLimits/read":
			// Only the isolated UI fixture creates this counter.
			if f, err := os.OpenFile("fixture-usage-count", os.O_APPEND|os.O_WRONLY, 0600); err == nil {
				_, _ = f.WriteString("1")
				_ = f.Close()
			}
			out = `{"accountId":"workspace","rateLimits":{"planType":"plus","credits":{"balance":1234,"hasCredits":true,"unlimited":false},"primary":{"windowDurationMins":300,"usedPercent":42,"resetsAt":1924992000},"secondary":{"windowDurationMins":10080,"usedPercent":74},"individualLimit":{"remainingPercent":67,"resetsAt":1924992000}},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":42,"windowDurationMins":300}},"review":{"limitId":"review","limitName":"Review","primary":{"windowDurationMins":60,"usedPercent":19}}}}`
		case "usage/read":
			out = `{"usage":{"tier":"Pro","observedAtMs":1924992000000,"window":{"resetsAtMs":1924992000000,"usedPercent":45,"windowDurationMins":300},"weekly":{"usedPercent":20,"resetsAtMs":1924992000000}}}`
		case "model/list":
			out = `{"data":[{"id":"catalog-visible","displayName":"Fixture Visible","isDefault":true},{"id":"catalog-hidden","displayName":"Fixture Hidden","hidden":true}]}`
		default:
			os.Exit(6)
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": json.RawMessage(out)})
	}
}
