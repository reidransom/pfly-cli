package cli

import "strings"

func onlineSource(ref string) string {
	if ref == "origin/main" {
		return "Live Website"
	}
	if name, ok := strings.CutPrefix(ref, "origin/"); ok && name != "" {
		return "online copy of " + name
	}
	return ref
}

func shortRevision(revision string) string {
	if revision == "" {
		return "none"
	}
	return revision[:min(7, len(revision))]
}
