//go:build windows

package terminal

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWindowsPTYInteractive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The CI runner may be elevated or a service account. This fixed local
	// test exercises only the native adapter, never the production entry gate.
	s, err := startWindowsPTY(ctx, 80, 24)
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
		_, _ = io.Copy(&buf, io.LimitReader(s, 256*1024))
		output <- buf.String()
	}()
	if _, err := s.Write([]byte("Write-Output ('allmy-' + 'pty-ok'); exit 7\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-output:
		if !strings.Contains(got, "allmy-pty-ok") {
			t.Fatalf("unexpected terminal output: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("ConPTY output deadline")
	}
	if code, err := s.Wait(); code != 7 || err != nil {
		t.Fatalf("exit: %d, %v", code, err)
	}
}

func TestWindowsPTYCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := startWindowsPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ConPTY cancellation did not finish")
	}
}

func TestWindowsPTYAuthorizationGate(t *testing.T) {
	if ordinaryWindowsUser() == nil {
		t.Skip("ordinary-user environment")
	}
	if s, err := StartWindowsPTY(context.Background(), 80, 24); err == nil {
		_ = s.Close()
		t.Fatal("noninteractive or elevated production terminal accepted")
	}
}
