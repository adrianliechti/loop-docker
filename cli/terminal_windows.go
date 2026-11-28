package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/containerd/console"
	"golang.org/x/sys/windows"
)

// A Windows console has separate input and screen-buffer handles. Use the
// handles supplied by the caller, including when the CLI is embedded.
type windowsTerminal struct {
	handle, output windows.Handle
	mode           uint32
}

func openTerminal(file, out *os.File) terminal {
	t := &windowsTerminal{handle: windows.Handle(file.Fd())}
	if err := windows.GetConsoleMode(t.handle, &t.mode); err != nil {
		return nil
	}
	if out != nil {
		t.output = windows.Handle(out.Fd())
	}
	return t
}

func (t *windowsTerminal) Size() (console.WinSize, error) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(t.output, &info); err != nil {
		return console.WinSize{}, err
	}
	return console.WinSize{
		Width:  uint16(info.Window.Right - info.Window.Left + 1),
		Height: uint16(info.Window.Bottom - info.Window.Top + 1),
	}, nil
}

func (t *windowsTerminal) SetRaw() error {
	if err := windows.GetConsoleMode(t.handle, &t.mode); err != nil {
		return err
	}
	mode := t.mode &^ (windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT |
		windows.ENABLE_QUICK_EDIT_MODE | windows.ENABLE_WINDOW_INPUT | windows.ENABLE_MOUSE_INPUT)
	mode |= windows.ENABLE_EXTENDED_FLAGS
	return setConsoleVTMode(t.handle, mode, windows.ENABLE_VIRTUAL_TERMINAL_INPUT)
}

func (t *windowsTerminal) DisableEcho() error {
	if err := windows.GetConsoleMode(t.handle, &t.mode); err != nil {
		return err
	}
	mode := (t.mode | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT) &^ windows.ENABLE_ECHO_INPUT
	return windows.SetConsoleMode(t.handle, mode)
}

func (t *windowsTerminal) Reset() error {
	return windows.SetConsoleMode(t.handle, t.mode)
}

func enableTerminalOutput(out io.Writer) (func(), error) {
	f, ok := out.(*os.File)
	if !ok || f == nil {
		return func() {}, nil
	}
	h := windows.Handle(f.Fd())
	var saved uint32
	if err := windows.GetConsoleMode(h, &saved); err != nil {
		// A redirected file or pipe receives the guest bytes verbatim.
		return func() {}, nil
	}
	// Attached crun clears ONLCR on the guest PTY. Let the screen buffer
	// return the cursor to column zero when it receives a bare LF.
	mode := (saved | windows.ENABLE_PROCESSED_OUTPUT) &^ windows.DISABLE_NEWLINE_AUTO_RETURN
	if err := setConsoleVTMode(h, mode, windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return nil, err
	}
	return func() { windows.SetConsoleMode(h, saved) }, nil
}

func setConsoleVTMode(h windows.Handle, mode, vtFlag uint32) error {
	err := windows.SetConsoleMode(h, mode|vtFlag)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		// Legacy console hosts reject VT flags.
		return windows.SetConsoleMode(h, mode&^vtFlag)
	}
	return err
}

var cancelSynchronousIO = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

// Windows console input and inherited pipe handles use synchronous reads.
// Pin those reads to one thread so cancellation targets just this input pump.
func copyInput(ctx context.Context, dst io.Writer, input *os.File) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const threadTerminate = 0x0001 // required by CancelSynchronousIo
	thread, err := windows.OpenThread(threadTerminate, false, windows.GetCurrentThreadId())
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	done := make(chan struct{})
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		// Retry if cancellation raced with entering ReadFile or ReadConsole.
		t := time.NewTicker(10 * time.Millisecond)
		defer t.Stop()
		for {
			cancelSynchronousIO.Call(uintptr(thread))
			// os.Pipe may also supply an overlapped handle.
			windows.CancelIoEx(windows.Handle(input.Fd()), nil)
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	})
	defer func() {
		close(done)
		if !stop() {
			<-stopped
		}
	}()
	return copyInputBytes(ctx, dst, input.Read)
}
