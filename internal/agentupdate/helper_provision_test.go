//go:build linux || windows

package agentupdate

import (
	"strings"
	"testing"
)

func TestHelperInstallPayloadBoundary(t *testing.T) {
	m, pub, priv := helperFixture(t)
	raw, sig := signedHelperFixture(t, m, priv)
	v, err := VerifyHelperRelease(raw, sig, pub, m.Version, m.Revision, m.ServerSequence, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	data, err := readVerifiedHelper(v, strings.NewReader("linux fixture"))
	if err != nil || string(data) != "linux fixture" {
		t.Fatal("valid helper payload rejected")
	}
	for _, value := range []string{"", "altered", "linux fixture extra"} {
		if _, err := readVerifiedHelper(v, strings.NewReader(value)); err == nil {
			t.Fatal("invalid helper payload accepted")
		}
	}
	if _, err := readVerifiedHelper(VerifiedHelper{}, strings.NewReader("linux fixture")); err == nil {
		t.Fatal("unverified helper payload accepted")
	}
	if InstallNativeHelper(raw, sig, m.Version, m.Revision, m.ServerSequence, strings.NewReader("linux fixture")) == nil {
		t.Fatal("untrusted signing key accepted by native installation")
	}
}
