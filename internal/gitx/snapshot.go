package gitx

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Snapshot is a local observation. Empty branch and revision denote detached
// and unborn HEAD respectively. Missing tracking refs have empty OIDs.
type Snapshot struct {
	Branch, Revision, DefaultBranch     string
	Remote                              string // Selected Git remote name.
	Origin                              string // Canonical repository identity without credentials.
	Dirty                               bool
	Operation                           string
	LocalMain, OriginMain, OriginBranch string
	UpstreamExists                      bool
	ComparisonRef                       string
	Ahead, Behind                       *int
	// Retain exact identity across Git operations without storing URL credentials.
	originDigest [sha256.Size]byte
	gitDir       string
	changes      [sha256.Size]byte
	mixed        bool
	unsupported  bool
	managed      bool
}

// Snapshot inspects an origin checkout without requiring a project contract.
func (c *Client) Snapshot(ctx context.Context, dir string) (Snapshot, error) {
	return c.SnapshotFor(ctx, dir, DefaultRemote)
}

// SnapshotWithContract resolves a managed repository and pins the exact URL
// and name across subsequent operations. An empty repository selects origin.
func (c *Client) SnapshotWithContract(ctx context.Context, dir, repository string) (Snapshot, error) {
	remote, err := c.ResolveRemote(ctx, dir, repository)
	if err != nil {
		return Snapshot{}, err
	}
	s, err := c.SnapshotFor(ctx, dir, remote)
	if err == nil && repository != "" {
		if s.originDigest != sha256.Sum256([]byte(repository)) {
			return s, workspaceChanged()
		}
		s.managed = true
	}
	return s, err
}

// LocalSnapshot reports the checkout without choosing a remote or comparing
// revisions. Status can still show local work if no website remote is safe.
func (c *Client) LocalSnapshot(ctx context.Context, dir string) (Snapshot, error) {
	var s Snapshot
	status, err := c.runGit(ctx, dir, "--no-optional-locks", "status", "--porcelain=v2", "-z",
		"--branch", "--no-ahead-behind", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return s, err
	}
	for record := range strings.SplitSeq(status.Stdout, "\x00") {
		switch {
		case strings.HasPrefix(record, "# branch.head "):
			s.Branch = strings.TrimPrefix(record, "# branch.head ")
		case strings.HasPrefix(record, "# branch.oid "):
			s.Revision = strings.TrimPrefix(record, "# branch.oid ")
		case record != "" && !strings.HasPrefix(record, "# "):
			s.Dirty = true
			if strings.HasPrefix(record, "u ") {
				s.Operation = "unresolved index"
			}
		}
	}
	if s.Branch == "" || (s.Revision != "(initial)" && !validOID(s.Revision)) {
		return s, newError(CodeGitCommand, ErrGitCommand, "Cannot determine the checked-out revision.", "")
	}
	if s.Branch == "(detached)" {
		// "(detached)" is itself a legal branch name.
		s.Branch, err = c.CurrentBranch(ctx, dir)
		if err != nil && !errors.Is(err, ErrDetachedHead) {
			return s, err
		}
	}
	if s.Dirty && s.Operation == "" {
		if err := s.observeChanges(dir, status.Stdout); err != nil {
			return s, err
		}
	}
	if s.Revision == "(initial)" {
		s.Revision = ""
	}
	return s, nil
}

// SnapshotFor reads local refs without fetching or refreshing the on-disk index.
func (c *Client) SnapshotFor(ctx context.Context, dir, remote string) (Snapshot, error) {
	if remote == "" {
		remote = DefaultRemote
	}
	if err := validateRemote(remote); err != nil {
		return Snapshot{}, err
	}
	s, err := c.LocalSnapshot(ctx, dir)
	s.Remote = remote
	if err != nil {
		return s, err
	}
	gitDir, err := c.runGit(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return s, err
	}
	s.gitDir = strings.TrimSuffix(gitDir.Stdout, "\n")
	for _, marker := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_START"} {
		_, err := os.Lstat(filepath.Join(s.gitDir, marker))
		if err == nil {
			s.Operation = marker
			break
		}
		if !os.IsNotExist(err) {
			return s, wrapError(CodeGitCommand, ErrGitCommand, err, "Cannot inspect unfinished Git operations.", "")
		}
	}
	s.DefaultBranch, err = c.defaultBranch(ctx, dir, remote)
	if err != nil {
		return s, err
	}
	origin, err := c.RemoteURL(ctx, dir, remote)
	if err != nil && !errors.Is(err, ErrNoOrigin) {
		return s, err
	}
	if origin != "" {
		s.Origin = originIdentity(dir, origin)
		s.originDigest = sha256.Sum256([]byte(origin))
	}

	mainRef, branchRef := trackingRef(remote, DefaultLiveBranch), trackingRef(remote, s.Branch)
	refs, err := c.runGit(ctx, dir, "for-each-ref", "--format=%(refname) %(objectname)",
		"refs/heads/main", mainRef, branchRef)
	if err != nil {
		return s, err
	}
	for line := range strings.Lines(refs.Stdout) {
		ref, oid, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if ref == "refs/heads/main" {
			s.LocalMain = oid
		}
		if ref == mainRef {
			s.OriginMain = oid
		}
		if ref == branchRef {
			s.OriginBranch = oid
		}
	}
	s.UpstreamExists = s.OriginBranch != ""
	baseline := s.OriginBranch
	if s.UpstreamExists {
		s.ComparisonRef = remote + "/" + s.Branch
	} else if s.OriginMain != "" {
		baseline, s.ComparisonRef = s.OriginMain, remote+"/main"
	}
	if baseline == "" || s.Revision == "" {
		return s, nil
	}
	counts, err := c.runGit(ctx, dir, "rev-list", "--left-right", "--count", s.Revision+"..."+baseline, "--")
	if err != nil {
		return s, err
	}
	left, right, _ := strings.Cut(strings.TrimSpace(counts.Stdout), "\t")
	ahead, errA := strconv.Atoi(left)
	behind, errB := strconv.Atoi(right)
	if errA != nil || errB != nil || ahead < 0 || behind < 0 {
		return s, newError(CodeGitCommand, ErrGitCommand, "Cannot compare local and shared revisions.", "")
	}
	s.Ahead, s.Behind = &ahead, &behind
	return s, nil
}

// Re-read the original remote even if a merge or checkout changes mise.toml.
func (c *Client) resnapshot(ctx context.Context, dir string, expected Snapshot) (Snapshot, error) {
	s, err := c.SnapshotFor(ctx, dir, expected.Remote)
	s.managed = expected.managed
	return s, err
}

func (s Snapshot) sameRemote(other Snapshot) bool {
	return s.Remote == other.Remote && s.Origin == other.Origin && s.originDigest == other.originDigest
}

func originIdentity(dir, origin string) string {
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil {
			return ""
		}
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		origin = u.String()
	} else if host, path, ok := splitSCPTarget(origin); ok {
		if _, name, found := strings.Cut(host, "@"); found {
			host = name
		}
		origin = host + ":" + path
	}
	return NormalizeRepoURL(resolveRelativeRemote(origin, dir))
}

// RequireWorkingBranch guards operations that write a local or remote branch.
func (s Snapshot) RequireWorkingBranch(clean bool) error {
	if s.Branch == "" && s.Operation == "" {
		return newError(CodeDetachedHead, ErrDetachedHead, "Use Git to check out a branch before continuing.", "")
	}
	return s.RequireCheckout(clean)
}

// RequireCheckout allows detached HEAD only when the tree is already clean.
func (s Snapshot) RequireCheckout(clean bool) error {
	switch {
	case s.Operation != "":
		return newError(CodeOperationInProgress, ErrOperationInProgress, "Finish the existing Git operation before continuing.", s.Operation)
	case !validOID(s.Revision):
		return newError(CodeUnbornHead, ErrUnbornHead, "The workspace has no checked-out commit.", "")
	case s.Branch == "" && s.Dirty:
		return newError(CodeDetachedHead, ErrDetachedHead, "Use Git to put your edits on a branch before continuing.", "")
	case clean && s.Dirty:
		return newError(CodeDirtyWorktree, ErrDirtyWorktree, "Save the changes in your workspace before continuing.", "")
	case s.Origin == "":
		return newError(CodeNoOrigin, ErrNoOrigin, "Configure the website repository as "+s.Remote+" before continuing.", "")
	}
	return nil
}

func defaultMismatch(remote string) error {
	return newError(CodeDefaultBranchMismatch, ErrDefaultBranchMismatch, "The default branch must be main. Ask the developer to check "+remote+".", "")
}

// CommitSubject reads the first line of the reviewed revision, independent of HEAD.
func (c *Client) CommitSubject(ctx context.Context, dir, revision string) (string, error) {
	if !validOID(revision) {
		return "", newError(CodeGitCommand, ErrGitCommand, "Cannot determine the revision to review.", "")
	}
	res, err := c.runGit(ctx, dir, "--no-replace-objects", "log", "-1", "--no-show-signature", "--format=%s", revision, "--")
	return strings.TrimSuffix(res.Stdout, "\n"), err
}
