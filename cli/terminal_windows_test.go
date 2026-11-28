package cli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// Use a private console so this also runs with redirected CI streams and
// changing the cursor or keyboard mode cannot disturb the invoking terminal.
func TestWindowsConsole(t *testing.T) {
	const child = "LOOP_DOCKER_TEST_PRIVATE_CONSOLE"
	if os.Getenv(child) == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestWindowsConsole$")
		cmd.Env = append(os.Environ(), child+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private console: %v\n%s", err, out)
		}
		return
	}
	open := func(name string) *os.File {
		t.Helper()
		f, err := os.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	in, out := open("CONIN$"), open("CONOUT$")
	mode := func(f *os.File) uint32 {
		t.Helper()
		var flags uint32
		if err := windows.GetConsoleMode(windows.Handle(f.Fd()), &flags); err != nil {
			t.Fatal(err)
		}
		return flags
	}
	h := windows.Handle(out.Fd())
	initialOut := mode(out) | windows.DISABLE_NEWLINE_AUTO_RETURN
	if err := windows.SetConsoleMode(h, initialOut); err != nil {
		t.Fatal(err)
	}
	initialIn := mode(in)
	tty := hostTerminal(in, out, true)
	if tty == nil {
		t.Fatal("custom console handles were not detected")
	}
	restore, err := enableTerminalOutput(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := tty.SetRaw(); err != nil {
		t.Fatal(err)
	}
	if got := mode(in); got&(windows.ENABLE_ECHO_INPUT|windows.ENABLE_LINE_INPUT|windows.ENABLE_PROCESSED_INPUT|windows.ENABLE_QUICK_EDIT_MODE) != 0 || got&windows.ENABLE_VIRTUAL_TERMINAL_INPUT == 0 {
		t.Fatalf("raw input mode %#x", got)
	}
	if err := windows.SetConsoleCursorPosition(h, windows.Coord{}); err != nil {
		t.Fatal(err)
	}
	// ls emits bare LF. Include CRLF, carriage return, and a VT cursor move
	// to also exercise existing line endings and shell line editing.
	if _, err := out.WriteString("long line\nx\r\nabc\rAB\x1b[1D"); err != nil {
		t.Fatal(err)
	}
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(h, &info); err != nil {
		t.Fatal(err)
	}
	if info.CursorPosition != (windows.Coord{X: 1, Y: 2}) {
		t.Fatalf("cursor after two lines and editing: %+v", info.CursorPosition)
	}
	if _, err := out.WriteString("1234567\nx"); err != nil {
		t.Fatal(err)
	}
	if err := windows.GetConsoleScreenBufferInfo(h, &info); err != nil || info.CursorPosition != (windows.Coord{X: 1, Y: 3}) {
		t.Fatalf("cursor after bare LF: %+v, %v", info.CursorPosition, err)
	}
	if err := tty.Reset(); err != nil {
		t.Fatal(err)
	}
	restore()
	if mode(in) != initialIn || mode(out) != initialOut {
		t.Fatal("original console modes were not restored")
	}
}
