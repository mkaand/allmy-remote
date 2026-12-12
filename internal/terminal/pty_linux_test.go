//go:build linux

package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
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
