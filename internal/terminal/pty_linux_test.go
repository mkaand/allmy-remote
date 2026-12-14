//go:build linux

package terminal

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxPTYInteractive(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("ordinary-user PTY integration cannot run as root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := StartLinuxPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if err := s.Resize(0, 40); err == nil {
		t.Fatal("invalid resize accepted")
	}
	output := make(chan string, 1)
	go func() {
		var buf strings.Builder
		_, _ = io.Copy(&buf, io.LimitReader(s, 64*1024))
		output <- buf.String()
	}()
	if _, err := s.Write([]byte("printf 'allmy-%s\\n' 'pty-ok'; stty size; exit 7\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-output:
		if !strings.Contains(got, "allmy-pty-ok") || !strings.Contains(got, "40 120") {
			t.Fatalf("unexpected interactive output: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("terminal output deadline")
	}
	if code, err := s.Wait(); code != 7 || err != nil {
		t.Fatalf("exit: %d, %v", code, err)
	}
}

func TestLinuxPTYCancel(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("ordinary-user PTY integration cannot run as root")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := StartLinuxPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("PTY cancellation did not finish")
	}
}

func TestLinuxPTYRootDenied(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root-only rejection test")
	}
	if s, err := StartLinuxPTY(context.Background(), 80, 24); err == nil {
		_ = s.Close()
		t.Fatal("root terminal accepted")
	}
}

// The test owns only its own ordinary-user PTY and a harmless sleeping child.
// A pidfd observes the exact child identity, even if its PID is later reused.
func TestLinuxPTYStopChildProcess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("ordinary-user PTY integration cannot run as root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := StartLinuxPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	child := make(chan int, 1)
	go func() {
		scan := bufio.NewScanner(io.LimitReader(s, 128*1024))
		pattern := regexp.MustCompile("ALLMY_CHILD=([0-9]+)")
		for scan.Scan() {
			if match := pattern.FindStringSubmatch(scan.Text()); match != nil {
				pid, _ := strconv.Atoi(match[1])
				child <- pid
				return
			}
		}
	}()
	if _, err := s.Write([]byte("sleep 120 & printf 'ALLMY_CHILD=%s\\n' \"$!\"; wait\r")); err != nil {
		t.Fatal(err)
	}
	var pid int
	select {
	case pid = <-child:
	case <-ctx.Done():
		t.Fatal("child PID missing")
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	cancel()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(poll, 5000)
	if err != nil || n != 1 || poll[0].Revents&unix.POLLIN == 0 {
		t.Fatalf("terminal child still alive after Stop: %v", err)
	}
}

func TestLinuxPTYShutdownUnderBackpressure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("ordinary-user PTY integration cannot run as root")
	}
	testPTYShutdownUnderBackpressure(t, func(ctx context.Context) (pressurePTY, error) {
		return StartLinuxPTY(ctx, 80, 24)
	}, "printf 'allmy-%s\\n' pressure; for ((i=0;i<512;i++)); do printf '%4096s\\n' x; done; sleep 30\r")
}

func TestLinuxRootPTYIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if os.Getuid() != 0 || os.Geteuid() != 0 || os.Getgid() != 0 || os.Getegid() != 0 {
		if s, err := StartLinuxRootPTY(ctx, 80, 24); err == nil {
			_ = s.Close()
			t.Fatal("root terminal accepted unprivileged caller")
		}
		return
	}
	t.Setenv("HOME", "/untrusted-home")
	t.Setenv("PATH", "/untrusted-path")
	s, err := StartLinuxRootPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	output := make(chan string, 1)
	go func() {
		var buf strings.Builder
		_, _ = io.Copy(&buf, io.LimitReader(s, 64*1024))
		output <- buf.String()
	}()
	command := "printf 'ALLMY_ROOT=%s:%s:%s\\n' \"$(/usr/bin/id -u)\" \"$HOME\" \"$PWD\"; exit 0\r"
	if _, err := s.Write([]byte(command)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-output:
		if !strings.Contains(got, "ALLMY_ROOT=0:/root:/root") {
			t.Fatalf("root identity/environment mismatch: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("root PTY output deadline")
	}
	if code, err := s.Wait(); code != 0 || err != nil {
		t.Fatalf("root PTY exit: %d, %v", code, err)
	}
}
