//go:build perfbaseline

package server

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"testing"
)

// Read samples back only after measurement. Holding a growing slice of rounds in
// memory would make the harness itself look like a leak on multi-day runs.
func perfReport(t *testing.T, file *os.File) {
	end, err := file.Seek(0, io.SeekCurrent)
	perfCheck(t, err)
	dec := json.NewDecoder(io.NewSectionReader(file, 0, end))
	var metadata json.RawMessage
	perfCheck(t, dec.Decode(&metadata))
	perfCheck(t, dec.Decode(&metadata)) // warm-up
	series := make(map[string][]int64)
	for {
		var sample map[string]int64
		err := dec.Decode(&sample)
		if err == io.EOF {
			break
		}
		perfCheck(t, err)
		for k, v := range sample {
			series[k] = append(series[k], v)
		}
	}
	n := len(series["round"])
	window := max(1, min(n/3, 10))
	delete(series, "round")
	delete(series, "elapsedMs")
	report := map[string]any{"samples": n, "window": window}
	// These guardrails flag sustained growth; a noisy peak alone isn't a leak.
	budgets := map[string]int64{"rssBytes": 64 << 20, "goroutines": 12, "handles": 32}
	for k, values := range series {
		p50, p95, peak, growth, last := perfStats(values, window)
		if limit, ok := budgets[k]; ok && growth > limit {
			t.Errorf("%s median grew by %d, budget %d", k, growth, limit)
		}
		if k == "children" && last > 0 {
			t.Errorf("%d direct children remained in final window", last)
		}
		report[k] = map[string]int64{"p50": p50, "p95": p95, "max": peak, "delta": growth}
	}
	perfCheck(t, json.NewEncoder(file).Encode(map[string]any{"summary": report}))
}

func perfStats(values []int64, window int) (p50, p95, peak, growth, final int64) {
	n := len(values)
	first, last := values[:window], values[n-window:]
	slices.Sort(first)
	slices.Sort(last)
	growth = last[(window-1)/2] - first[(window-1)/2]
	final = last[(window-1)/2]
	slices.Sort(values)
	return values[(n-1)/2], values[(95*n-1)/100], values[n-1], growth, final
}

func TestPerfStats(t *testing.T) {
	p50, p95, peak, growth, last := perfStats([]int64{1, 90, 2, 7, 9, 8}, 3)
	if p50 != 7 || p95 != 90 || peak != 90 || growth != 6 || last != 8 {
		t.Fatalf("p50=%d p95=%d max=%d delta=%d", p50, p95, peak, growth)
	}
}
