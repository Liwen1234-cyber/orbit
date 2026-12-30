//go:build !windows

package core

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestKillByPIDRefusesDifferentExecutable(t *testing.T) {
	wrongImage := filepath.Join(t.TempDir(), "not-the-current-process")
	if err := KillByPID(os.Getpid(), wrongImage); err == nil {
		t.Fatal("KillByPID accepted a mismatched executable path")
	}
	if err := syscall.Kill(os.Getpid(), 0); err != nil {
		t.Fatalf("KillByPID signalled the test process: %v", err)
	}
}

func TestKillByPIDRejectsInvalidPID(t *testing.T) {
	if err := KillByPID(0, "mihomo"); err == nil {
		t.Fatal("KillByPID accepted PID 0")
	}
}

func TestKillByPIDHelper(t *testing.T) {
	if os.Getenv("XEHN_STOP_TEST_CHILD") != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, "ready")
	for {
		time.Sleep(time.Second)
	}
}

func TestKillByPIDStopsMatchingExecutable(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestKillByPIDHelper$")
	cmd.Env = append(os.Environ(), "XEHN_STOP_TEST_CHILD=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitResult := make(chan error, 1)
	go func() { waitResult <- cmd.Wait() }()
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			<-waitResult
		}
	}()

	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- line
	}()
	select {
	case line := <-ready:
		if strings.TrimSpace(line) != "ready" {
			t.Fatalf("child did not become ready: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child process did not become ready")
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := KillByPID(cmd.Process.Pid, executable); err != nil {
		t.Fatalf("KillByPID failed for its matching child: %v", err)
	}
	<-waitResult // SIGTERM is expected to produce a non-zero wait status.
	waited = true
}
