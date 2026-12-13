//go:build windows

package terminal

import (
	"bufio"
	"context"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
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

func TestWindowsPTYStopChildProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := startWindowsPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	child := make(chan uint32, 1)
	go func() {
		scan := bufio.NewScanner(io.LimitReader(s, 256*1024))
		pattern := regexp.MustCompile("ALLMY_CHILD=([0-9]+)")
		for scan.Scan() {
			if match := pattern.FindStringSubmatch(scan.Text()); match != nil {
				pid, _ := strconv.ParseUint(match[1], 10, 32)
				child <- uint32(pid)
				// Continue draining during ConPTY shutdown.
				_, _ = io.Copy(io.Discard, s)
				return
			}
		}
	}()
	// Launch a harmless sleeping process in the shell's job. Split the
	// marker so the echoed command line cannot match a PID.
	command := "$p=Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 120' -WindowStyle Hidden -PassThru; Write-Output ('ALLMY_'+'CHILD='+$p.Id)\r"
	if _, err := s.Write([]byte(command)); err != nil {
		t.Fatal(err)
	}
	var pid uint32
	select {
	case pid = <-child:
	case <-ctx.Done():
		t.Fatal("child PID missing")
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	cancel()
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ConPTY Stop did not complete")
	}
	event, err := windows.WaitForSingleObject(handle, 5000)
	if err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("terminal child still alive after Stop: %v", err)
	}
}

func TestWindowsPTYShutdownUnderBackpressure(t *testing.T) {
	testPTYShutdownUnderBackpressure(t, func(ctx context.Context) (pressurePTY, error) {
		return startWindowsPTY(ctx, 80, 24)
	}, "Write-Output ('allmy-'+'pressure'); for ($i=0; $i -lt 512; $i++) { [Console]::WriteLine(('x' * 4096)) }; Start-Sleep -Seconds 30\r")
}

func TestWindowsAdministratorPTYIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if windowsTerminalIdentity(true) != nil {
		if s, err := StartWindowsAdministratorPTY(ctx, 80, 24); err == nil {
			_ = s.Close()
			t.Fatal("administrator terminal accepted ineligible identity")
		}
		t.Log("administrator execution unavailable in this runner; rejection verified")
		return
	}
	t.Setenv("ALLMY_UNTRUSTED_ENVIRONMENT", "inherited")
	t.Setenv("PSModulePath", "C:\\untrusted-modules")
	s, err := StartWindowsAdministratorPTY(ctx, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	output := make(chan string, 1)
	go func() {
		var buf strings.Builder
		_, _ = io.Copy(&buf, io.LimitReader(s, 256*1024))
		output <- buf.String()
	}()
	command := "$p=[Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent()); Write-Output ('ALLMY_ADMIN='+$p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)); Write-Output ('ALLMY_CLEAN='+(-not (Test-Path Env:ALLMY_UNTRUSTED_ENVIRONMENT))); exit 0\r"
	if _, err := s.Write([]byte(command)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-output:
		if !strings.Contains(got, "ALLMY_ADMIN=True") || !strings.Contains(got, "ALLMY_CLEAN=True") {
			t.Fatalf("administrator identity mismatch: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("administrator ConPTY output deadline")
	}
	if code, err := s.Wait(); code != 0 || err != nil {
		t.Fatalf("administrator ConPTY exit: %d, %v", code, err)
	}
}

func TestAdministratorGroupGate(t *testing.T) {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		attributes uint32
		want       bool
	}{
		{0, false},
		{windows.SE_GROUP_USE_FOR_DENY_ONLY, false},
		{windows.SE_GROUP_ENABLED | windows.SE_GROUP_USE_FOR_DENY_ONLY, false},
		{windows.SE_GROUP_ENABLED, true},
	} {
		if enabledAdministratorGroup([]windows.SIDAndAttributes{{Sid: sid, Attributes: tc.attributes}}) != tc.want {
			t.Fatal("incorrect administrator group classification")
		}
	}
	if enabledAdministratorGroup(nil) {
		t.Fatal("missing administrator group accepted")
	}
}

func TestAdministratorEnvironmentIsolation(t *testing.T) {
	t.Setenv("PATH", "C:\\untrusted")
	t.Setenv("PSModulePath", "C:\\untrusted")
	t.Setenv("ALLMY_SECRET_FIXTURE", "secret")
	raw := administratorEnvironment("C:\\Windows\\System32")
	text := string(utf16.Decode(raw))
	if !strings.HasSuffix(text, "\x00\x00") ||
		!strings.Contains(text, "PATH=C:\\Windows\\System32\x00") ||
		!strings.Contains(text, "PSModulePath=C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\Modules\x00") ||
		strings.Contains(text, "untrusted") || strings.Contains(text, "ALLMY_SECRET_FIXTURE") {
		t.Fatal("administrator environment was not isolated")
	}
}
