//go:build perfbaseline

package server

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func perfOS(t *testing.T) (rss, handles, children int64) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Fatal(err)
	}
	var total, pages int64
	if _, err := fmt.Sscan(string(data), &total, &pages); err != nil {
		t.Fatal(err)
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		data, err := os.ReadFile("/proc/self/task/" + task.Name() + "/children")
		if errors.Is(err, os.ErrNotExist) {
			continue
		} // An OS thread exited between reads.
		if err != nil {
			t.Fatal(err)
		}
		children += int64(len(strings.Fields(string(data))))
	}
	// ReadDir temporarily opens the directory itself.
	return pages * int64(os.Getpagesize()), int64(len(fds) - 1), children
}
