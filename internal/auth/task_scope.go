package auth

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	taskRepository = regexp.MustCompile(`^/git/[a-z0-9][a-z0-9-]{0,63}\.git$`)
	taskBranch     = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)
	taskRevision   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	dnsLabel       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// ValidRepositoryPath checks the exact Dash path before any Git URL cleanup.
func ValidRepositoryPath(path string) bool {
	return taskRepository.MatchString(path)
}

// ValidTaskOrigin restricts the credential helper to canonical Dash origins.
func ValidTaskOrigin(origin string) bool {
	host := httpsHostname(origin)
	return host == "r2ware.dev" || strings.HasSuffix(host, ".r2ware.dev")
}

// Live sites can use a different host. In both cases require an exact HTTPS
// origin, including any non-default port, without a path or credentials.
func httpsHostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	authority := host
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" || host != strings.ToLower(host) {
			return ""
		}
		authority = "[" + host + "]"
	} else {
		if len(host) > 253 {
			return ""
		}
		for label := range strings.SplitSeq(host, ".") {
			if !dnsLabel.MatchString(label) {
				return ""
			}
		}
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil || port[0] == '0' || port == "443" {
			return ""
		}
		authority += ":" + port
	}
	if raw != "https://"+authority {
		return ""
	}
	return host
}

// ValidHTTPSOrigin checks a canonical public HTTPS origin without a trailing slash.
func ValidHTTPSOrigin(origin string) bool {
	return httpsHostname(origin) != ""
}

// ValidTaskID checks a canonical UUIDv4 for a grant, upload or publication.
func ValidTaskID(id string) bool {
	return publishID.MatchString(id)
}

// ValidTaskRevision checks the literal branch and object ID of a deployment.
func ValidTaskRevision(branch, revision string) bool {
	return branch != "live" && taskBranch.MatchString(branch) &&
		taskRevision.MatchString(revision) && strings.Trim(revision, "0") != ""
}

// Invalid combinations have no lifetime and must never reach the helper.
func (req TaskRequest) maxLifetime() time.Duration {
	if !ValidRepositoryPath(req.RepositoryPath) {
		return 0
	}
	switch req.Task {
	case "remote-status":
		if req.Branch == "" && req.Revision == "" && req.Environment == "" &&
			req.TargetURL == "" && req.IntentID == "" && (req.UploadID == "" || ValidTaskID(req.UploadID)) {
			return 30 * time.Second
		}
	case "deploy":
		if req.UploadID != "" || !ValidTaskRevision(req.Branch, req.Revision) {
			return 0
		}
		switch req.Environment {
		case "preview":
			if req.Branch != "main" && req.TargetURL == "" && req.IntentID == "" {
				return 10 * time.Minute
			}
		case "live":
			if req.Branch == "main" && ValidHTTPSOrigin(req.TargetURL) &&
				(req.IntentID == "" || ValidTaskID(req.IntentID)) {
				return 10 * time.Minute
			}
		}
	}
	return 0
}
