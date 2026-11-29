package main

import "runtime/debug"

// CI supplies the same immutable preview build version to both executables.
var agentVersion string

func version() string {
	if agentVersion != "" {
		return agentVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		var revision string
		var modified bool
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
		if len(revision) >= 8 {
			value := "0.2.0-dev+" + revision[:8]
			if modified {
				value += ".dirty"
			}
			return value
		}
	}
	return "0.2.0-dev+unversioned"
}

func versionLabel() string {
	return "v" + version()
}
