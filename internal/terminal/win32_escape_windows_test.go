package terminal

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type consoleInputRecord struct {
	EventType uint16
	_         uint16
	Event     [16]byte
}

type consoleKeyEventRecord struct {
	KeyDown         int32
	RepeatCount     uint16
	VirtualKeyCode  uint16
	VirtualScanCode uint16
	UnicodeChar     uint16
	ControlKeyState uint32
}

var (
	kernel32Mod          = windows.NewLazySystemDLL("kernel32.dll")
	procReadConsoleInput = kernel32Mod.NewProc("ReadConsoleInputW")
)

func TestConPTYEscapeHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_CONPTY_KEY_HELPER") != "1" {
		return
	}
	inHandle, err := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	if err != nil {
		fmt.Printf("ERR:%v\n", err)
		os.Exit(2)
	}
	fmt.Println("READY")
	var rec consoleInputRecord
	var read uint32
	for {
		r1, _, callErr := procReadConsoleInput.Call(
			uintptr(inHandle),
			uintptr(unsafe.Pointer(&rec)),
			1,
			uintptr(unsafe.Pointer(&read)),
		)
		if r1 == 0 {
			fmt.Printf("ERR:%v\n", callErr)
			os.Exit(3)
		}
		if read == 0 || rec.EventType != 1 { // KEY_EVENT
			continue
		}
		ev := (*consoleKeyEventRecord)(unsafe.Pointer(&rec.Event[0]))
		if ev.KeyDown == 0 {
			continue
		}
		fmt.Printf("KEY:vk=%d,uc=%d,cs=%d\n", ev.VirtualKeyCode, ev.UnicodeChar, ev.ControlKeyState)
		if ev.VirtualKeyCode == 81 { // 'Q' quits helper
			os.Exit(0)
		}
	}
}

func TestConPTYDeliversEscapeAfterWin32ShiftEnter(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sess, err := StartSession(StartOptions{
		ID:      "term_esc_probe",
		Name:    "esc-probe",
		Cwd:     t.TempDir(),
		Command: exe,
		Args:    []string{"-test.run=^TestConPTYEscapeHelperProcess$"},
		Env:     append(os.Environ(), "BYSPACE_CONPTY_KEY_HELPER=1"),
		Rows:    24,
		Cols:    80,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	outCh := make(chan string, 64)
	unsub, _ := sess.Subscribe(func(ev OutputEvent) {
		outCh <- string(ev.Data)
	})
	t.Cleanup(unsub)

	waitFor := func(substr string) string {
		deadline := time.After(4 * time.Second)
		var buf strings.Builder
		for {
			if strings.Contains(buf.String(), substr) {
				return buf.String()
			}
			select {
			case chunk := <-outCh:
				buf.WriteString(chunk)
			case <-deadline:
				t.Fatalf("timed out waiting for %q; got %q", substr, buf.String())
			}
		}
	}

	waitFor("READY")

	// Send Win32 Shift+Enter first — this triggers OpenConsole's irreversible
	// _encounteredWin32InputModeSequence = true flag.
	if err := sess.WriteInput([]byte("\x1b[13;28;13;1;16;1_")); err != nil {
		t.Fatal(err)
	}
	waitFor("KEY:vk=13,uc=13,cs=16")

	// Now send Win32 Escape (down + up) — OpenConsole must deliver VK_ESCAPE (27).
	if err := sess.WriteInput([]byte("\x1b[27;1;27;1;0;1_\x1b[27;1;27;0;0;1_")); err != nil {
		t.Fatal(err)
	}
	waitFor("KEY:vk=27,uc=27,cs=0")

	// Also verify Win32 Alt+x delivers 'x' (vk=88, uc=120) with LEFT_ALT_PRESSED (2).
	if err := sess.WriteInput([]byte("\x1b[88;45;120;1;2;1_\x1b[88;45;120;0;2;1_")); err != nil {
		t.Fatal(err)
	}
	waitFor("KEY:vk=88,uc=120,cs=2")
}
