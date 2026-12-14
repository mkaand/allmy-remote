//go:build linux || windows

// The separate helper executable supports signed installation preflight and
// explicit privileged isolated enrollment. Shell runtime activation remains
// unavailable until the protected launcher and lifecycle gates pass.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/agentupdate"
)

var (
	helperVersion  = "development"
	helperRevision = "unknown"
	helperSequence = "0"
)

type installationProof struct {
	Manifest  []byte `json:"manifest"`
	Signature []byte `json:"signature"`
}

func checkInstallation(r io.Reader, action func() error) error {
	const maxProof = 128 * 1024
	raw, err := io.ReadAll(io.LimitReader(r, maxProof+1))
	if err != nil || len(raw) > maxProof {
		return errors.New("invalid installation proof")
	}
	var proof installationProof
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&proof) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid installation proof")
	}
	return verifyInstallationProof(proof, action)
}

func verifyInstallationProof(proof installationProof, action func() error) error {
	sequence, err := strconv.ParseUint(helperSequence, 10, 64)
	if err != nil || sequence == 0 {
		return errors.New("invalid helper build identity")
	}
	key, err := agentupdate.TrustedKey()
	if err != nil {
		return err
	}
	v, err := agentupdate.VerifyHelperRelease(proof.Manifest, proof.Signature, key,
		"v"+helperVersion, helperRevision, sequence, runtime.GOOS+"/"+runtime.GOARCH)
	if err != nil {
		return err
	}
	return withRunningInstallation(v, action)
}

type isolatedEnrollmentInput struct {
	Proof     installationProof `json:"proof"`
	Origin    string            `json:"origin"`
	Device    string            `json:"device"`
	Grant     string            `json:"grant"`
	Principal string            `json:"principal"`
	Consent   string            `json:"consent"`
}

func decodeIsolatedEnrollment(input io.Reader) (isolatedEnrollmentInput, error) {
	const limit = 132 * 1024
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	defer clear(raw)
	if err != nil || len(raw) > limit {
		return isolatedEnrollmentInput{}, errors.New("invalid enrollment input")
	}
	var data isolatedEnrollmentInput
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&data) != nil || d.Decode(new(any)) != io.EOF ||
		data.Consent != "enable-elevated-terminal" || data.Device == "" || data.Principal == "" ||
		data.Origin == "" || data.Grant == "" || len(data.Proof.Manifest) == 0 || len(data.Proof.Signature) == 0 {
		return isolatedEnrollmentInput{}, errors.New("invalid enrollment input")
	}
	return data, nil
}

func enrollIsolated(input io.Reader) error {
	data, err := decodeIsolatedEnrollment(input)
	if err != nil {
		return err
	}
	return verifyInstallationProof(data.Proof, func() error {
		// Do not inherit an environment proxy or cookie jar. The isolated
		// HTTPS server must pass normal TLS validation.
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return errors.New("unexpected default transport")
		}
		transport := defaultTransport.Clone()
		transport.Proxy = nil
		defer transport.CloseIdleConnections()
		base := &http.Client{Transport: transport, Timeout: 10 * time.Second}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return agent.EnrollNativeIsolatedHelper(ctx, data.Origin, data.Device, data.Grant, data.Principal, base)
	})
}

func run(args []string, input io.Reader, output io.Writer) error {
	if len(args) == 1 && args[0] == "--version" {
		_, err := fmt.Fprintln(output, "v"+helperVersion)
		return err
	}
	if len(args) == 1 && args[0] == "--verify-installation" {
		if err := checkInstallation(input, func() error { return nil }); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER INSTALLATION PREFLIGHT PASS")
		return err
	}
	if len(args) == 1 && args[0] == "--verify-local-consent" {
		if err := checkInstallation(input, agent.VerifyNativeHelperAuthorization); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER LOCAL AUTHORIZATION PREFLIGHT PASS")
		return err
	}
	if len(args) == 1 && args[0] == "--enroll-isolated" {
		if err := enrollIsolated(input); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER ISOLATED ENROLLMENT COMMITTED")
		return err
	}
	if len(args) == 1 && args[0] == "--revoke-local-consent" {
		if err := checkInstallation(input, agent.RevokeNativeHelperConsent); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER LOCAL CONSENT WITHDRAWN")
		return err
	}
	return errors.New("terminal helper activation unavailable")
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "AllMy Remote terminal helper unavailable")
		os.Exit(1)
	}
}
