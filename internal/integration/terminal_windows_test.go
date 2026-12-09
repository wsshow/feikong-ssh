package integration

import (
	"io"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsInteractivePTY(t *testing.T) {
	e := testEnv(t, "", false)
	exe := binaryPath(t)
	inReader, inWriter, err := os.Pipe()
	check(t, err)
	defer inReader.Close()
	defer inWriter.Close()
	outReader, outWriter, err := os.Pipe()
	check(t, err)
	defer outReader.Close()
	defer outWriter.Close()
	var console windows.Handle
	check(t, windows.CreatePseudoConsole(windows.Coord{X: 84, Y: 25},
		windows.Handle(inReader.Fd()), windows.Handle(outWriter.Fd()), 0, &console))
	defer windows.ClosePseudoConsole(console)
	output := readTerminal(outReader)

	attr, err := windows.NewProcThreadAttributeList(1)
	check(t, err)
	defer attr.Delete()
	// Pseudoconsole is an opaque handle consumed directly by the attribute API.
	update := windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")
	result, _, callErr := update.Call(uintptr(unsafe.Pointer(attr.List())), 0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, uintptr(console), unsafe.Sizeof(console), 0, 0)
	if result == 0 {
		t.Fatal(callErr)
	}
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attr.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	argv, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "--config", e.configFile, "target"}))
	check(t, err)
	var child windows.ProcessInformation
	check(t, windows.CreateProcess(nil, argv, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT,
		nil, nil, &startup.StartupInfo, &child))
	_ = inReader.Close()
	_ = outWriter.Close()
	defer windows.CloseHandle(child.Process)
	_ = windows.CloseHandle(child.Thread)
	defer func() { _ = windows.TerminateProcess(child.Process, 1) }()

	output.waitFor(t, "pty-ready")
	wantDimensions(t, e.remote.pty, 84, 25)
	check(t, windows.ResizePseudoConsole(console, windows.Coord{X: 120, Y: 42}))
	wantDimensions(t, e.remote.resize, 120, 42)
	// A console in line-input mode would withhold these bytes until Enter.
	_, err = io.WriteString(inWriter, "windows-key-without-newline")
	check(t, err)
	output.waitFor(t, "windows-key-without-newline")
	_, err = io.WriteString(inWriter, "end-session")
	check(t, err)
	state, err := windows.WaitForSingleObject(child.Process, 5000)
	check(t, err)
	if state != windows.WAIT_OBJECT_0 {
		t.Fatal("Windows console child did not exit")
	}
	var code uint32
	check(t, windows.GetExitCodeProcess(child.Process, &code))
	if code != 0 {
		t.Fatalf("console child exit code %d", code)
	}
}
