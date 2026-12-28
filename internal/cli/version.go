package cli

import "runtime/debug"

// version is set by the linker for releases.
var version string

// Version returns the version of this program. Builds without one have the commit instead.
func Version() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "unknown"
}
