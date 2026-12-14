//go:build windows

package agent

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestHelperPipePeerRejectsInvalidHandles(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	if verifyHelperPipePeer(0, windows.CurrentProcess(), true, sid, 1, false) == nil ||
		verifyHelperPipePeer(windows.CurrentProcess(), windows.CurrentProcess(), false, sid, 1, false) == nil {
		t.Fatal("non-pipe handle accepted")
	}
}
