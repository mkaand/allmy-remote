//go:build linux || windows

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHelperEntryPointFailsClosed(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"--version"}, strings.NewReader(""), &out); err != nil ||
		out.String() != "v"+helperVersion+"\n" {
		t.Fatal("invalid helper version output")
	}
	for _, args := range [][]string{nil, {"--run"}, {"--install"}, {"--verify-installation", "path"}, {"--verify-local-consent", "path"}, {"--enroll-isolated", "grant"}, {"--revoke-local-consent", "path"}} {
		out.Reset()
		if err := run(args, strings.NewReader(""), &out); err == nil || out.Len() != 0 {
			t.Fatal("unapproved helper action accepted")
		}
	}
	for _, proof := range []string{"", "{}", "{}{}", `{"manifest":"AA==","signature":"AA=="}`, strings.Repeat("x", 128*1024+1)} {
		out.Reset()
		if err := run([]string{"--verify-installation"}, strings.NewReader(proof), &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid installation proof accepted")
		}
	}
}

func TestIsolatedEnrollmentEntryRejectsUnverifiedRequests(t *testing.T) {
	for _, body := range []string{
		"",
		"{}",
		`{"proof":{"manifest":"AA==","signature":"AA=="},"origin":"https://127.0.0.1:12345","device":"device","grant":"grant","principal":"1000","consent":"enable-elevated-terminal"}`,
		`{"proof":{"manifest":"AA==","signature":"AA=="},"origin":"https://127.0.0.1:12345","device":"device","grant":"grant","principal":"1000"}`,
		strings.Repeat("x", 132*1024+1),
	} {
		var out bytes.Buffer
		if err := run([]string{"--enroll-isolated"}, strings.NewReader(body), &out); err == nil || out.Len() != 0 {
			t.Fatal("unverified enrollment accepted")
		}
	}
	var out bytes.Buffer
	if err := run([]string{"--revoke-local-consent"}, strings.NewReader("{}"), &out); err == nil || out.Len() != 0 {
		t.Fatal("unverified local consent withdrawal accepted")
	}
}
