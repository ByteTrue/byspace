package daemon

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (r checkoutRequest) forgeRead() bool {
	switch r.Type {
	case "checkout_pr_status_request", "pull_request_timeline_request", "checkout.forge.get_check_details.request", "checkout.github.get_check_details.request":
		return true
	}
	return false
}
func (t forgeTarget) readDetail(r checkoutRequest, status result, sha string, out result) {
	timeline := r.Type == "pull_request_timeline_request"
	out["details"] = nil
	if timeline {
		out["items"], out["error"], out["prNumber"] = []result{}, result{"kind": "not_found", "message": "No matching change request"}, r.PrNumber
	} else {
		out["error"] = checkoutError("NOT_ALLOWED", "No matching check for this checkout")
	}
	if status == nil || (r.RepoOwner != "" || r.RepoName != "") && r.RepoOwner+"/"+r.RepoName != t.project || r.ChangeRequestNumber != 0 && status["number"] != r.ChangeRequestNumber {
		return
	}
	if timeline {
		if r.PrNumber != status["number"] {
			return
		}
		items, truncated, e := t.activity(r.PrNumber)
		if e != nil {
			out["error"] = result{"kind": "unknown", "message": "Unable to load discussion"}
			return
		}
		out["error"], out["items"], out["truncated"] = nil, items, truncated
		return
	}
	for _, check := range status["checks"].([]result) {
		if r.CheckRunID <= 0 || check["checkRunId"] != r.CheckRunID {
			continue
		}
		id := strconv.Itoa(r.CheckRunID)
		details := result{"checkRunId": r.CheckRunID, "name": check["name"], "url": check["url"], "status": check["status"]}
		if t.cli == "gh" {
			raw, e := t.run("api", "--hostname", t.host, "repos/"+t.project+"/check-runs/"+id)
			var c result
			if e != nil || json.Unmarshal([]byte(raw), &c) != nil || c["head_sha"] != sha || c["id"] != float64(r.CheckRunID) {
				out["error"] = checkoutError("UNKNOWN", "Cannot verify check run")
				return
			}
			details["status"], details["conclusion"] = c["status"], c["conclusion"]
			output := object(c["output"])
			details["output"] = result{"title": output["title"], "summary": output["summary"], "text": output["text"]}
		} else if t.cli == "glab" {
			raw, e := t.run("api", "--hostname", t.host, "projects/"+url.PathEscape(t.project)+"/pipelines/"+id+"/jobs")
			var jobs []result
			if e != nil || json.Unmarshal([]byte(raw), &jobs) != nil {
				out["error"] = checkoutError("UNKNOWN", "Cannot load pipeline jobs")
				return
			}
			stages := []result{}
			for _, j := range jobs {
				name := str(j["stage"])
				index := slices.IndexFunc(stages, func(s result) bool { return s["name"] == name })
				if index < 0 {
					index = len(stages)
					stages = append(stages, result{"name": name, "status": j["status"], "jobs": []result{}})
				}
				stage := stages[index]
				if j["status"] == "failed" {
					stage["status"] = "failed"
				}
				stage["jobs"] = append(stage["jobs"].([]result), result{"id": j["id"], "name": j["name"], "stage": name, "status": j["status"], "rawStatus": j["status"], "allowFailure": j["allow_failure"] == true})
			}
			details["pipeline"] = result{"id": r.CheckRunID, "status": check["status"], "sha": sha, "url": check["url"], "stages": stages}
		}
		out["details"], out["error"], out["success"] = details, nil, true
		return
	}
}
func (t forgeTarget) activity(number int) ([]result, bool, error) {
	n := strconv.Itoa(number)
	paths := []string{"repos/" + t.project + "/issues/" + n + "/comments?per_page=100", "repos/" + t.project + "/pulls/" + n + "/reviews?per_page=100", "repos/" + t.project + "/pulls/" + n + "/comments?per_page=100"}
	args := []string{"api", "--hostname", t.host}
	if t.cli == "glab" {
		paths = []string{"projects/" + url.PathEscape(t.project) + "/merge_requests/" + n + "/notes?per_page=100"}
	} else if t.cli == "tea" {
		args = []string{"api", "--login", t.login}
		paths = paths[:2]
	}
	items := []result{}
	truncated := false
	for _, path := range paths {
		raw, err := t.run(append(args, path)...)
		var rows []result
		if err != nil || json.Unmarshal([]byte(raw), &rows) != nil || rows == nil {
			return nil, false, cliFailed
		}
		truncated = truncated || len(rows) >= 100
		for _, row := range rows {
			author := str(object(row["user"])["login"])
			if t.cli == "glab" {
				author = str(object(row["author"])["username"])
			}
			id, ok := row["id"].(float64)
			if !ok {
				continue
			}
			item := result{"kind": "comment", "id": strconv.FormatInt(int64(id), 10), "body": str(row["body"])}
			if author != "" {
				item["author"] = author
			}
			when := str(row["created_at"])
			if strings.Contains(path, "/reviews?") {
				item["kind"] = "review"
				item["reviewState"] = "commented"
				if s := strings.ToLower(str(row["state"])); s == "approved" || s == "changes_requested" {
					item["reviewState"] = s
				}
				if submitted := str(row["submitted_at"]); submitted != "" {
					when = submitted
				}
			}
			if date, e := time.Parse(time.RFC3339, when); e == nil {
				item["createdAt"] = date.UnixMilli()
			}
			if link := str(row["html_url"]); strings.HasPrefix(link, "https://"+t.host+"/") {
				item["url"] = link
			}
			if file := str(row["path"]); file != "" {
				location := result{"path": file}
				if n, ok := row["line"].(float64); ok {
					location["line"] = n
				}
				item["location"] = location
			}
			if parent, ok := row["pull_request_review_id"].(float64); ok {
				item["reviewId"] = strconv.FormatInt(int64(parent), 10)
			}
			items = append(items, item)
		}
	}
	slices.SortStableFunc(items, func(a, b result) int {
		x, _ := a["createdAt"].(int64)
		y, _ := b["createdAt"].(int64)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	})
	return items, truncated, nil
}
