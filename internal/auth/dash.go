package auth

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	repository = regexp.MustCompile(`^/git/[a-z0-9][a-z0-9-]{0,63}\.git$`)
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// ValidSiteLabel checks new sites and preview hosts, not legacy Git paths.
func ValidSiteLabel(site string) bool { return dnsLabel.MatchString(site) }

// ValidRepositoryPath checks the exact Dash path before any Git URL cleanup.
func ValidRepositoryPath(path string) bool {
	return repository.MatchString(path)
}

// ValidDashOrigin restricts hosting credentials to canonical Dash origins.
func ValidDashOrigin(origin string) bool {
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
