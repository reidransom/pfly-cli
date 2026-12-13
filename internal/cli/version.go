package cli

import (
	"runtime/debug"
	"strings"
)

// Version is stamped at build time via -ldflags; defaults to module build info or "dev".
var Version = "dev"

// ResolvedVersion returns the stamped CLI version, falling back to Go build info
// (for binaries installed via `go install ...@vX.Y.Z`) and finally "dev".
func ResolvedVersion() string {
	v := strings.TrimSpace(Version)
	if v != "" && v != "dev" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		mv := strings.TrimSpace(info.Main.Version)
		if mv != "" && mv != "(devel)" {
			return mv
		}
	}
	return "dev"
}
