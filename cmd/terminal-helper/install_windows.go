//go:build windows

package main

import "github.com/mkaand/allmy-remote/internal/agentupdate"

func verifyInstalled(v agentupdate.VerifiedHelper) error {
	return agentupdate.VerifyInstalledWindowsHelper(v)
}
