package cli

import (
	"strings"

	"github.com/reidransom/pfly-cli/internal/gitx"
)

func onlineSource(ref string) string {
	remote, name, _ := strings.Cut(ref, "/")
	if name == "" || (remote != gitx.DefaultRemote && remote != gitx.FallbackRemote) {
		return ref
	}
	if name == gitx.DefaultLiveBranch {
		return "Live Website"
	}
	return "online copy of " + name
}

func shortRevision(revision string) string {
	if revision == "" {
		return "none"
	}
	return revision[:min(7, len(revision))]
}
