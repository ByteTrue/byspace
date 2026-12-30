package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/ByteTrue/byspace/internal/daemon"
)

func listUsage(ctx context.Context, o options) (result, error) {
	req := daemon.AccessRequest{Type: "usage.list_reports.request", AgentID: o.agent, ForceRefresh: o.refresh}
	if len(o.args) == 2 && o.args[0] == "inspect" && o.agent == "" {
		if _, err := daemon.Usage(ctx, o.home, daemon.AccessRequest{Type: req.Type}); err != nil {
			return nil, err
		}
		req.ReportIDs = []string{o.args[1]}
	} else if len(o.args) != 0 && (len(o.args) != 1 || o.args[0] != "ls") {
		return nil, errors.New("INVALID_OPTIONS: usage ls [--agent <id>] or usage inspect <report-id>")
	}
	return daemon.Usage(ctx, o.home, req)
}

func printUsage(w io.Writer, o options, out result) error {
	rows, _ := out["reports"].([]any)
	enc := json.NewEncoder(w)
	if len(o.args) == 2 {
		if !o.json {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(rows[0])
	}
	if o.json {
		return enc.Encode(rows)
	}
	for _, raw := range rows {
		row := raw.(result)
		report, _ := json.Marshal(row["report"])
		if _, err := fmt.Fprintln(w, row["id"], row["sourceLabel"], row["account"].(result)["label"], string(report)); err != nil {
			return err
		}
	}
	return nil
}
