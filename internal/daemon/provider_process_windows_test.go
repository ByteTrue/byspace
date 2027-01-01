package daemon

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Like a Windows npm launcher, the parent starts the real tool with its
// stdout pipe. Killing only the launcher leaves the read blocked until EOF.
func TestProviderLauncherExit(t *testing.T) {
	const flag = "-test.run=^TestProviderLauncherExit$"
	switch os.Getenv("BYSPACE_TEST_LAUNCH_ROLE") {
	case "tool":
		fmt.Println("ready")
		time.Sleep(6 * time.Second)
		return
	case "launcher":
		child := exec.Command(os.Args[0], flag)
		child.Env = append(os.Environ(), "BYSPACE_TEST_LAUNCH_ROLE=tool")
		child.Stdout = os.Stdout
		child.Run()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], flag)
	cmd.Env = append(os.Environ(), "BYSPACE_TEST_LAUNCH_ROLE=launcher")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	wait, err := startProviderProcess(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer wait()
	s := bufio.NewScanner(out)
	if !s.Scan() || s.Text() != "ready" {
		t.Fatal("launcher did not start")
	}
	start := time.Now()
	cancel()
	for s.Scan() {
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("tool retained launcher pipe after cancellation")
	}
}
