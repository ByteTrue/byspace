package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

const usageHelp = `byspace usage ls [--host ADDRESS | --addr ADDRESS] [--server-id ID] [--json | -q]
byspace usage inspect REPORT_ID [--host ADDRESS | --addr ADDRESS] [--server-id ID] [--json]

List or inspect cached account reports on the selected Host. Copy the exact report ID from usage ls.`

func runUsageCmd(args []string, stdout, stderr io.Writer, globalHost *string) int {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	var addr, pin, selectorError string
	single := func(dst *string, message string) func(string) error {
		return func(value string) error {
			trimmed := strings.TrimSpace(value)
			if *dst != "" || trimmed == "" || strings.HasPrefix(trimmed, "-") {
				selectorError = message
				return errors.New(message)
			}
			*dst = value
			return nil
		}
	}
	const hostSelectorError = "Choose one non-empty Host address using --host or --addr"
	fs.Func("addr", "Host address", single(&addr, hostSelectorError))
	fs.Func("host", "Host address", single(&addr, hostSelectorError))
	fs.Func("server-id", "expected Host ID", single(&pin, "Specify one non-empty --server-id"))
	asJSON := fs.Bool("json", false, "JSON output")
	quiet := fs.Bool("q", false, "report IDs only")
	fs.BoolVar(quiet, "quiet", false, "report IDs only")
	var hostID string
	fail := func(code, message string) int {
		if *asJSON {
			_ = writeJSON(stdout, map[string]string{"serverId": hostID, "code": code, "error": message})
		} else {
			fmt.Fprintf(stderr, "byspace usage: %s: %s\n", code, message)
		}
		return 1
	}

	if globalHost != nil {
		args = append([]string{"--host=" + *globalHost}, args...)
	}
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, usageHelp)
			return 0
		}
		*asJSON = *asJSON || slices.Contains(args, "--json")
		if selectorError == "" {
			selectorError = "Check the selectors with byspace usage --help"
		}
		return fail("invalid_input", selectorError)
	}

	sub := "ls"
	if fs.NArg() != 0 {
		sub = fs.Arg(0)
	}
	switch sub {
	case "ls", "list":
		if fs.NArg() > 1 || (*asJSON && *quiet) {
			return fail("invalid_input", "Use usage ls with at most one output mode")
		}
	case "inspect":
		if fs.NArg() != 2 || strings.TrimSpace(fs.Arg(1)) == "" || *quiet {
			return fail("invalid_input", "Specify one exact report ID from usage ls")
		}
	default:
		return fail("invalid_input", "Choose usage ls or usage inspect REPORT_ID")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		var refusal *rpcError
		if errors.As(err, &refusal) && refusal.code != "" {
			return fail(refusal.code, "Host rejected the connection. Check its access settings")
		}
		return fail("connection_failed", "Could not connect to the selected Host")
	}
	defer ws.CloseNow()
	defer serverInfoByConn.Delete(ws)
	hostID, _ = serverInfoFor(ws)["serverId"].(string)
	if hostID == "" || (pin != "" && hostID != pin) {
		return fail("host_mismatch", "Check the selected Host ID")
	}

	const operation = "provider.usage.list"
	const requestID = "cli_usage"
	if err := sendSessionReq(ctx, ws, map[string]any{"type": operation + ".request", "requestId": requestID}); err != nil {
		return fail("connection_failed", "Could not request account usage from the Host")
	}
	payload, err := waitSessionResp(ctx, ws, operation+".response", "")
	if err != nil {
		var refusal *rpcError
		if err.Error() == "Permission denied for "+operation+".request" ||
			(errors.As(err, &refusal) && (refusal.code == "access_denied" || refusal.code == "permission_denied")) {
			return fail("permission_denied", "The selected session cannot read Host account usage")
		}
		return fail("usage_unavailable", "Could not read account usage. Check the connection and Host version")
	}
	raw, err := json.Marshal(payload["providers"])
	var reports []providers.AccountUsage
	if payload["requestId"] != requestID || err != nil || json.Unmarshal(raw, &reports) != nil || reports == nil {
		return fail("invalid_response", "The Host did not return a matching usage report list")
	}
	for _, report := range reports {
		if report.ID == "" || report.HostID != hostID || report.Status == "" {
			return fail("invalid_response", "The Host returned a report without a matching identity or status")
		}
	}

	if sub == "inspect" {
		index := slices.IndexFunc(reports, func(report providers.AccountUsage) bool {
			return report.ID == fs.Arg(1)
		})
		if index < 0 {
			return fail("report_not_found", "Unknown usage report on this Host. Run usage ls for its exact ID")
		}
		report := reports[index]
		if *asJSON {
			err = writeJSON(stdout, report)
		} else {
			err = printUsageReport(stdout, report)
		}
	} else if *asJSON {
		err = writeJSON(stdout, reports)
	} else if *quiet {
		ids := make([]string, 0, len(reports))
		for _, report := range reports {
			ids = append(ids, report.ID)
		}
		err = writeQuiet(stdout, ids)
	} else {
		rows := make([][]string, 0, len(reports))
		for _, report := range reports {
			rows = append(rows, []string{report.ID, report.DisplayName, report.AccountLabel, report.Status, usageSummary(report)})
		}
		err = renderTable(stdout, []string{"REPORT ID", "SOURCE", "ACCOUNT", "STATUS", "USAGE"}, rows)
	}
	if err != nil {
		fmt.Fprintln(stderr, "byspace usage: could not write account usage")
		return 1
	}
	return 0
}

func usageSummary(report providers.AccountUsage) string {
	sample := report
	if report.LastSuccessful != nil {
		sample = *report.LastSuccessful
	}
	metrics := make([]string, 0, len(sample.Windows)+len(sample.Balances))
	for _, window := range sample.Windows {
		metrics = append(metrics, usageWindowSummary(window))
	}
	for _, balance := range sample.Balances {
		metrics = append(metrics, usageBalanceSummary(balance))
	}
	if len(metrics) == 0 {
		return ""
	}
	text := strings.Join(metrics, " · ")
	if report.LastSuccessful != nil {
		return "Last successful: " + text
	}
	return text
}

func printUsageReport(w io.Writer, report providers.AccountUsage) error {
	var out strings.Builder
	fmt.Fprintln(&out, "Host", report.HostID)
	fmt.Fprintln(&out, "Report", report.ID)
	fmt.Fprintln(&out, "Source", report.DisplayName)
	if report.AccountLabel != "" {
		fmt.Fprintln(&out, "Account", report.AccountLabel)
	}
	fmt.Fprintln(&out, "Status", report.Status)
	if report.Error != nil {
		fmt.Fprintln(&out, *report.Error)
	}
	if report.LastSuccessful != nil {
		fmt.Fprintln(&out, "Last successful sample")
		printUsageSample(&out, *report.LastSuccessful)
	} else {
		printUsageSample(&out, report)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func printUsageSample(out *strings.Builder, report providers.AccountUsage) {
	if report.PlanLabel != nil {
		fmt.Fprintln(out, "Plan", *report.PlanLabel)
	}
	if report.FetchedAt != nil {
		fmt.Fprintln(out, "Fetched", *report.FetchedAt)
	}
	for _, window := range report.Windows {
		fmt.Fprintln(out, usageWindowSummary(window))
		if window.ResetsAt != nil {
			fmt.Fprintln(out, "  Resets", *window.ResetsAt)
		}
	}
	for _, balance := range report.Balances {
		fmt.Fprintln(out, usageBalanceSummary(balance))
		if balance.ResetsAt != nil {
			fmt.Fprintln(out, "  Resets", *balance.ResetsAt)
		}
	}
	for _, detail := range report.Details {
		fmt.Fprintf(out, "%s: %s\n", detail.Label, detail.Value)
	}
}

func usageWindowSummary(window providers.AccountUsageWindow) string {
	return fmt.Sprintf("%s: %s used, %s remaining", window.Label, usageNumber(window.UsedPct, "%"), usageNumber(window.RemainingPct, "%"))
}

func usageBalanceSummary(balance providers.AccountUsageBalance) string {
	return fmt.Sprintf("%s: %s used, %s remaining, %s limit (%s)", balance.Label, usageNumber(balance.Used, ""), usageNumber(balance.Remaining, ""), usageNumber(balance.Limit, ""), balance.Unit)
}

func usageNumber(value *float64, unit string) string {
	if value == nil {
		return "unknown"
	}
	return strconv.FormatFloat(*value, 'f', -1, 64) + unit
}
