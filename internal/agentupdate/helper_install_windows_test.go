//go:build windows

package agentupdate

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestProtectedWindowsHelperFileACL(t *testing.T) {
	for _, tc := range []struct {
		sddl string
		want bool
	}{
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)", true},
		{"O:SYD:P(A;;FA;;;BA)(A;;FA;;;SY)", true},
		{"O:BUD:P(A;;FA;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BU)", false},
		{"O:BAD:P(A;;FA;;;SY)(A;;FA;;;SY)", false},
		{"O:BAD:P(A;;FR;;;SY)(A;;FA;;;BA)", false},
		{"O:BAD:P(D;;FA;;;SY)(A;;FA;;;BA)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if protectedHelperFileACL(sd) != tc.want {
			t.Fatalf("unexpected ACL classification: %s", tc.sddl)
		}
	}
	if protectedHelperFileACL(nil) {
		t.Fatal("missing ACL accepted")
	}
}
