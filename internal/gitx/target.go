package gitx

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reidransom/pfly-cli/internal/auth"
	"github.com/reidransom/pfly-cli/internal/bootstrap"
)

const (
	// DefaultOrigin is the default r2ware origin used to expand bare site slugs.
	DefaultOrigin = auth.DefaultOrigin
	// DefaultWorkingBranch is the default non-main working branch created for local editing.
	DefaultWorkingBranch = "preview"
	// DefaultLiveBranch is the default live/production branch name when origin/HEAD is unset.
	DefaultLiveBranch = "main"
)

var (
	slugPattern   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	branchPattern = regexp.MustCompile(`^[a-z](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
)

// TargetKind describes how a repository argument was classified by ParseRepoTarget.
type TargetKind string

const (
	TargetKindSlug  TargetKind = "slug"
	TargetKindHTTPS TargetKind = "https"
	TargetKindHTTP  TargetKind = "http"
	TargetKindSSH   TargetKind = "ssh"
	TargetKindLocal TargetKind = "local"
)

// RepoTarget holds the parsed and normalized representation of a repository argument.
type RepoTarget struct {
	Raw       string
	Kind      TargetKind
	RepoURL   string
	Origin    string
	Slug      string
	LocalPath string
	IsBare    bool
}

// ValidateBranchName validates a working branch name against Dash's branch grammar
// (^[a-z](?:[a-z0-9-]{0,30}[a-z0-9])?$) and rejects reserved live branch names ("main", "live").
func ValidateBranchName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return newError(CodeInvalidBranchName, ErrInvalidBranchName, "branch name is required", "")
	}
	if trimmed != name {
		return newError(CodeInvalidBranchName, ErrInvalidBranchName,
			fmt.Sprintf("invalid branch name %q", name),
			"branch name must not contain leading or trailing whitespace")
	}
	if trimmed == "main" || trimmed == "live" {
		return newError(CodeInvalidBranchName, ErrInvalidBranchName,
			fmt.Sprintf("branch name %q is reserved and cannot be used as a working branch", trimmed), "")
	}
	if !branchPattern.MatchString(trimmed) {
		return newError(CodeInvalidBranchName, ErrInvalidBranchName,
			fmt.Sprintf("invalid branch name %q", trimmed),
			"branch name must be 1-32 lowercase letters, digits, or hyphens, starting with a letter and not ending with a hyphen")
	}
	return nil
}

// ParseRepoTarget parses a repository target specified as an HTTPS/HTTP/SSH URL,
// file:// URL, local filesystem path (bare repo or existing Git workspace), or
// bare site slug (expanded to <defaultOrigin>/git/<slug>.git).
func ParseRepoTarget(input, defaultOrigin string) (RepoTarget, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, "repository is required", "")
	}

	if strings.Contains(trimmed, "://") {
		return parseURLTarget(trimmed)
	}

	if !startsWithLocalPathPrefix(trimmed) && !pathExists(trimmed) {
		if userHost, repoPath, ok := splitSCPTarget(trimmed); ok {
			return parseSCPTarget(trimmed, userHost, repoPath)
		}
	}

	if looksLikeExplicitLocalPath(trimmed) {
		return parseLocalTarget(trimmed)
	}

	if slugPattern.MatchString(trimmed) {
		origin, err := auth.NormalizeOrigin(defaultOrigin)
		if err != nil {
			return RepoTarget{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
				fmt.Sprintf("invalid default origin %q", defaultOrigin), "")
		}
		return RepoTarget{
			Raw:     trimmed,
			Kind:    TargetKindSlug,
			RepoURL: fmt.Sprintf("%s/git/%s.git", origin, trimmed),
			Origin:  origin,
			Slug:    trimmed,
		}, nil
	}

	if pathExists(trimmed) {
		return parseLocalTarget(trimmed)
	}

	return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
		fmt.Sprintf("invalid repository %q", trimmed),
		"expected a site slug, Git URL, or local repository directory")
}

func parseURLTarget(raw string) (RepoTarget, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return RepoTarget{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
			fmt.Sprintf("invalid repository URL %q", raw), "")
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https", "http":
		origin, err := bootstrap.NormalizeOrigin(raw)
		if err != nil {
			return RepoTarget{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
				fmt.Sprintf("invalid repository URL %q", raw), "")
		}

		cleanPath := cleanURLPath(u.Path)
		slug, err := extractSlugFromSlashPath(cleanPath)
		if err != nil {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid repository URL %q", raw), "repository path is missing")
		}

		userPrefix := ""
		if u.User != nil {
			userPrefix = u.User.String() + "@"
		}
		hostPort := strings.TrimPrefix(origin, scheme+"://")
		repoURL := scheme + "://" + userPrefix + hostPort + cleanPath

		kind := TargetKindHTTPS
		if scheme == "http" {
			kind = TargetKindHTTP
		}
		return RepoTarget{
			Raw:     raw,
			Kind:    kind,
			RepoURL: repoURL,
			Origin:  origin,
			Slug:    slug,
		}, nil

	case "ssh", "git":
		hostname := strings.ToLower(u.Hostname())
		if hostname == "" {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid repository URL %q", raw), "host is required")
		}
		cleanPath := cleanURLPath(u.Path)
		slug, err := extractSlugFromSlashPath(cleanPath)
		if err != nil {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid repository URL %q", raw), "repository path is missing")
		}

		port := u.Port()
		if scheme == "ssh" && port == "22" {
			port = ""
		}
		hostPort := formatHostPort(hostname, port)
		userPrefix := ""
		if u.User != nil {
			userPrefix = u.User.String() + "@"
		}
		repoURL := scheme + "://" + userPrefix + hostPort + cleanPath

		return RepoTarget{
			Raw:     raw,
			Kind:    TargetKindSSH,
			RepoURL: repoURL,
			Slug:    slug,
		}, nil

	case "file":
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid file repository URL %q", raw), "remote file URLs are not supported")
		}
		if strings.TrimSpace(u.Path) == "" {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid file repository URL %q", raw), "path is required")
		}
		absPath, err := filepath.Abs(filepath.Clean(u.Path))
		if err != nil {
			return RepoTarget{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
				fmt.Sprintf("invalid file repository URL %q", raw), "")
		}
		slug, err := extractSlugFromLocalPath(absPath)
		if err != nil {
			return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
				fmt.Sprintf("invalid file repository URL %q", raw), "cannot determine repository name from path")
		}
		return RepoTarget{
			Raw:       raw,
			Kind:      TargetKindLocal,
			RepoURL:   absPath,
			Slug:      slug,
			LocalPath: absPath,
			IsBare:    isBareRepoDir(absPath),
		}, nil

	default:
		return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
			fmt.Sprintf("unsupported repository URL scheme %q", u.Scheme),
			"supported schemes are https, http, ssh, git, and file")
	}
}

func parseSCPTarget(raw, userHost, repoPath string) (RepoTarget, error) {
	cleanedPath := strings.TrimRight(repoPath, "/")
	if cleanedPath == "" {
		return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
			fmt.Sprintf("invalid SSH repository %q", raw), "repository path is missing")
	}
	slug, err := extractSlugFromSlashPath(cleanedPath)
	if err != nil {
		return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
			fmt.Sprintf("invalid SSH repository %q", raw), "cannot determine repository name")
	}

	normUserHost := normalizeSCPUserHost(userHost)
	return RepoTarget{
		Raw:     raw,
		Kind:    TargetKindSSH,
		RepoURL: normUserHost + ":" + cleanedPath,
		Slug:    slug,
	}, nil
}

func parseLocalTarget(raw string) (RepoTarget, error) {
	expanded := expandTilde(raw)
	absPath, err := filepath.Abs(filepath.Clean(expanded))
	if err != nil {
		return RepoTarget{}, wrapError(CodeInvalidRepoTarget, ErrInvalidRepoTarget, err,
			fmt.Sprintf("invalid local repository path %q", raw), "")
	}
	slug, err := extractSlugFromLocalPath(absPath)
	if err != nil {
		return RepoTarget{}, newError(CodeInvalidRepoTarget, ErrInvalidRepoTarget,
			fmt.Sprintf("invalid local repository path %q", raw), "cannot determine repository name from path")
	}
	return RepoTarget{
		Raw:       raw,
		Kind:      TargetKindLocal,
		RepoURL:   absPath,
		Slug:      slug,
		LocalPath: absPath,
		IsBare:    isBareRepoDir(absPath),
	}, nil
}

// NormalizeRepoURL returns a canonical comparison key for a Git repository URL or
// local repository path so equivalent URLs (e.g. with/without ".git", trailing "/",
// default ports, uppercase hosts, SCP vs ssh://, or file:// vs local path) compare equal.
func NormalizeRepoURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return trimmed
		}
		scheme := strings.ToLower(u.Scheme)
		switch scheme {
		case "http", "https":
			origin, err := bootstrap.NormalizeOrigin(trimmed)
			if err != nil {
				return trimmed
			}
			p := stripGitSuffix(cleanURLPath(u.Path))
			return origin + p

		case "ssh", "git":
			hostname := strings.ToLower(u.Hostname())
			port := u.Port()
			if scheme == "ssh" && port == "22" {
				port = ""
			}
			hostPort := formatHostPort(hostname, port)
			userPrefix := ""
			if u.User != nil && u.User.Username() != "" {
				userPrefix = u.User.Username() + "@"
			}
			p := stripGitSuffix(cleanURLPath(u.Path))
			return scheme + "://" + userPrefix + hostPort + p

		case "file":
			return "local:" + canonicalLocalPath(u.Path)
		}
		return trimmed
	}

	if !startsWithLocalPathPrefix(trimmed) && !pathExists(trimmed) {
		if userHost, repoPath, ok := splitSCPTarget(trimmed); ok {
			normUserHost := normalizeSCPUserHost(userHost)
			p := stripGitSuffix(cleanURLPath("/" + strings.TrimLeft(repoPath, "/")))
			return "ssh://" + normUserHost + p
		}
	}

	return "local:" + canonicalLocalPath(expandTilde(trimmed))
}

// SameRepoURL reports whether two repository URLs or local paths refer to the same repository.
func SameRepoURL(a, b string) bool {
	na := NormalizeRepoURL(a)
	nb := NormalizeRepoURL(b)
	return na != "" && na == nb
}

func startsWithLocalPathPrefix(s string) bool {
	return s == "." || s == ".." ||
		strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../") ||
		strings.HasPrefix(s, "~/")
}

func looksLikeExplicitLocalPath(s string) bool {
	if startsWithLocalPathPrefix(s) {
		return true
	}
	if strings.ContainsRune(s, '/') || (os.PathSeparator != '/' && strings.ContainsRune(s, os.PathSeparator)) {
		return true
	}
	return false
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func expandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func splitSCPTarget(raw string) (userHost, repoPath string, ok bool) {
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, " \t\r\n") {
		return "", "", false
	}

	var colonIdx int
	if bracketStart := strings.IndexByte(raw, '['); bracketStart >= 0 {
		bracketEnd := strings.IndexByte(raw[bracketStart:], ']')
		if bracketEnd < 0 {
			return "", "", false
		}
		after := bracketStart + bracketEnd + 1
		if after >= len(raw) || raw[after] != ':' {
			return "", "", false
		}
		colonIdx = after
	} else {
		colonIdx = strings.IndexByte(raw, ':')
		if colonIdx <= 0 {
			return "", "", false
		}
	}

	userHost = raw[:colonIdx]
	repoPath = raw[colonIdx+1:]
	if userHost == "" || repoPath == "" {
		return "", "", false
	}
	if strings.ContainsRune(userHost, '/') {
		return "", "", false
	}
	if user, host, hasAt := strings.Cut(userHost, "@"); hasAt {
		if user == "" || host == "" {
			return "", "", false
		}
	}
	return userHost, repoPath, true
}

func normalizeSCPUserHost(userHost string) string {
	if user, host, ok := strings.Cut(userHost, "@"); ok {
		return user + "@" + strings.ToLower(host)
	}
	return strings.ToLower(userHost)
}

func cleanURLPath(rawPath string) string {
	if rawPath == "" {
		return ""
	}
	cleaned := path.Clean("/" + strings.TrimLeft(rawPath, "/"))
	if cleaned == "/" {
		return "/"
	}
	return strings.TrimRight(cleaned, "/")
}

func stripGitSuffix(p string) string {
	return strings.TrimSuffix(p, ".git")
}

func extractSlugFromSlashPath(p string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(p), "/")
	if trimmed == "" || trimmed == "/" {
		return "", ErrInvalidRepoTarget
	}
	base := path.Base(trimmed)
	slug := strings.TrimSuffix(base, ".git")
	if slug == "" || slug == "." || slug == ".." || slug == "/" {
		return "", ErrInvalidRepoTarget
	}
	return slug, nil
}

func extractSlugFromLocalPath(absPath string) (string, error) {
	cleaned := filepath.Clean(absPath)
	base := filepath.Base(cleaned)
	slug := strings.TrimSuffix(base, ".git")
	if slug == "" || slug == "." || slug == ".." || slug == string(os.PathSeparator) {
		return "", ErrInvalidRepoTarget
	}
	return slug, nil
}

func formatHostPort(hostname, port string) string {
	switch {
	case port != "":
		return net.JoinHostPort(hostname, port)
	case strings.Contains(hostname, ":"):
		return "[" + hostname + "]"
	default:
		return hostname
	}
}

func canonicalLocalPath(p string) string {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

// isBareRepoDir performs a lightweight filesystem check for a bare Git repository.
// Authoritative checks inside Client methods also query git rev-parse.
func isBareRepoDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return false
	}
	headInfo, err := os.Stat(filepath.Join(dir, "HEAD"))
	if err != nil || headInfo.IsDir() {
		return false
	}
	objInfo, err := os.Stat(filepath.Join(dir, "objects"))
	if err != nil || !objInfo.IsDir() {
		return false
	}
	refInfo, err := os.Stat(filepath.Join(dir, "refs"))
	if err != nil || !refInfo.IsDir() {
		return false
	}
	return true
}
