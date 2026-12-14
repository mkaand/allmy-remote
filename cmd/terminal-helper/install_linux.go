//go:build linux

package main

import "github.com/mkaand/allmy-remote/internal/agentupdate"

func withRunningInstallation(v agentupdate.VerifiedHelper, action func() error) error {
	return agentupdate.WithRunningLinuxHelper(v, action)
}
