//go:build linux || windows

// The separate helper executable currently supports only offline installation
// preflight. The network runtime is deliberately not connected to this entry
// point until protected consent, local login and native lifecycle gates pass.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"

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

func checkInstallation(r io.Reader) error {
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
	return verifyInstalled(v)
}

func run(args []string, input io.Reader, output io.Writer) error {
	if len(args) == 1 && args[0] == "--version" {
		_, err := fmt.Fprintln(output, "v"+helperVersion)
		return err
	}
	if len(args) == 1 && args[0] == "--verify-installation" {
		if err := checkInstallation(input); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER INSTALLATION PREFLIGHT PASS")
		return err
	}
	if len(args) == 1 && args[0] == "--verify-local-consent" {
		if err := checkInstallation(input); err != nil {
			return err
		}
		if err := agent.VerifyNativeHelperAuthorization(); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "HELPER LOCAL AUTHORIZATION PREFLIGHT PASS")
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
