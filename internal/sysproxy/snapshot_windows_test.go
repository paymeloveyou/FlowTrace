//go:build windows

package sysproxy

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A snapshot finds this process and its ports as the system tells them,
// and keeps what it read: a port listened on after it was read is not in
// it, and is in the next one.
func TestSnapshot(t *testing.T) {
	self := uint32(os.Getpid())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	first, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	snap := TakeSnapshot()
	if got := snap.ProcessName(self); !strings.EqualFold(got, filepath.Base(exe)) {
		t.Errorf("this process is %q, want %q", got, filepath.Base(exe))
	}
	pids := snap.PIDs(func(name string) bool { return strings.EqualFold(name, filepath.Base(exe)) })
	if !pids[self] {
		t.Errorf("this process is not among those named %q: %v", filepath.Base(exe), pids)
	}
	if got := snap.PIDs(func(string) bool { return false }); len(got) != 0 {
		t.Errorf("processes named nothing: %v", got)
	}
	listening := snap.ListeningPIDs(func(name string) bool { return strings.EqualFold(name, filepath.Base(exe)) })
	if !listening[self] {
		t.Errorf("this process, which listens on %s, is not among those that listen: %v", first.Addr(), listening)
	}
	if got := snap.ListeningPIDs(func(string) bool { return false }); len(got) != 0 {
		t.Errorf("listening processes named nothing: %v", got)
	}
	ports := snap.ProcessListeners(self)
	if !slices.Contains(ports, first.Addr().String()) {
		t.Fatalf("%s is not among the ports of this process: %q", first.Addr(), ports)
	}
	if !slices.Equal(ports, ProcessListeners(self)) {
		t.Errorf("the ports of a snapshot %q, of the system %q", ports, ProcessListeners(self))
	}
	if got := snap.ProcessListeners(0); got != nil {
		t.Errorf("the ports of process 0: %q", got)
	}

	second, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if slices.Contains(snap.ProcessListeners(self), second.Addr().String()) {
		t.Errorf("a snapshot read again has a port listened on since: %s", second.Addr())
	}
	if !slices.Contains(TakeSnapshot().ProcessListeners(self), second.Addr().String()) {
		t.Errorf("the next snapshot has no port %s", second.Addr())
	}

	// No snapshot is the system as it is each time.
	var none *Snapshot
	if got := none.ProcessName(self); !strings.EqualFold(got, filepath.Base(exe)) {
		t.Errorf("this process, without a snapshot, is %q", got)
	}
	if !slices.Contains(none.ProcessListeners(self), second.Addr().String()) {
		t.Errorf("without a snapshot, no port %s", second.Addr())
	}

	// Detect finds what DetectFrom of a snapshot of now does.
	if a, b := Detect(), DetectFrom(TakeSnapshot()); a.Mode != b.Mode || a.OwnerPID != b.OwnerPID || a.OwnerProcess != b.OwnerProcess || a.ProxyServer != b.ProxyServer {
		t.Errorf("Detect %+v, DetectFrom %+v", a, b)
	}
}

// The processes walked one by one are named as each is asked about alone,
// and among them is this one, and the one that started it.
func TestProcesses(t *testing.T) {
	self := uint32(os.Getpid())
	procs := readProcesses()
	if procs[self] == "" {
		t.Fatalf("this process is not among the %d read", len(procs))
	}
	for pid, name := range procs {
		if got := processName(pid); got != name && got != "" {
			t.Errorf("process %d is %q walked, %q asked about alone", pid, name, got)
		}
	}
	if got := parentID(self); got != uint32(os.Getppid()) {
		t.Errorf("this process was started by %d, the system says %d", got, os.Getppid())
	}
	if got := processName(0xfffffffc); got != "" {
		t.Errorf("a process that does not run is %q", got)
	}

	// A process that ended is not running, though this one holds it open.
	cmd := exec.Command(os.Getenv("ComSpec"), "/c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := uint32(cmd.Process.Pid)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if imageName(pid) == "" {
		t.Skip("the system forgot the process that ended at once")
	}
	if name, ok := readProcesses()[pid]; ok {
		t.Errorf("the process that ended is among those that run, as %q", name)
	}
	if got := processName(pid); got != "" {
		t.Errorf("the process that ended is %q", got)
	}
}

func BenchmarkReadProcesses(b *testing.B) {
	for b.Loop() {
		readProcesses()
	}
}

func BenchmarkProcessName(b *testing.B) {
	self := uint32(os.Getpid())
	for b.Loop() {
		processName(self)
	}
}

func BenchmarkListeningPIDs(b *testing.B) {
	for b.Loop() {
		TakeSnapshot().ListeningPIDs(func(string) bool { return true })
	}
}
