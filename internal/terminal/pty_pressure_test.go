//go:build windows || linux

package terminal

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

type pressurePTY interface {
	io.ReadWriteCloser
	Resize(uint16, uint16) error
	Wait() (int, error)
}

// Exercise simultaneous input, resize and Stop while the output consumer
// deliberately stops reading. Use a finite local workload, no network or
// external processes outside the test's own PTY. A failed shutdown is a
// test failure, not a reason to abandon the adapter's live session marker.
func testPTYShutdownUnderBackpressure(t *testing.T, start func(context.Context) (pressurePTY, error), command string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	s, err := start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	marker := make(chan bool, 1)
	go func() {
		scan := bufio.NewScanner(io.LimitReader(s, 256*1024))
		for scan.Scan() {
			if strings.Contains(scan.Text(), "allmy-pressure") {
				marker <- true
				return
			}
		}
		marker <- false
	}()
	initial := make(chan error, 1)
	go func() {
		_, err := s.Write([]byte(command))
		initial <- err
	}()
	select {
	case err := <-initial:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("initial input did not finish")
	}
	select {
	case ok := <-marker:
		if !ok {
			t.Fatal("pressure workload did not start")
		}
	case <-ctx.Done():
		t.Fatal("pressure workload start deadline")
	}
	inputDone, resizeDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(inputDone)
		input := bytes.Repeat([]byte("x"), MaxData)
		for ctx.Err() == nil {
			if _, err := s.Write(input); err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(resizeDone)
		for ctx.Err() == nil {
			if err := s.Resize(120, 40); err != nil {
				return
			}
			if err := s.Resize(80, 24); err != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	time.Sleep(time.Second)
	cancel()
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	select {
	case err := <-closed:
		if err != nil && !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
	case <-deadline.C:
		t.Fatal("native Close blocked under pressure")
	}
	for _, done := range []chan struct{}{inputDone, resizeDone} {
		select {
		case <-done:
		case <-deadline.C:
			t.Fatal("native I/O worker survived Close")
		}
	}
	waited := make(chan struct{})
	go func() {
		_, _ = s.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-deadline.C:
		t.Fatal("native Wait blocked after Close")
	}
}
