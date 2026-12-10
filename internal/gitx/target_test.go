package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRepoTarget(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	localWorktree := filepath.Join(tmpDir, "my-workspace")
	if err := os.MkdirAll(filepath.Join(localWorktree, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir local worktree: %v", err)
	}

	localBare := filepath.Join(tmpDir, "expfly.git")
	for _, sub := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(localBare, sub), 0o755); err != nil {
			t.Fatalf("mkdir bare %s: %v", sub, err)
		}
	}
	if err := os.WriteFile(filepath.Join(localBare, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatalf("write bare HEAD: %v", err)
	}

	tests := []struct {
		name          string
		input         string
		defaultOrigin string
		wantKind      TargetKind
		wantRepoURL   string
		wantOrigin    string
		wantSlug      string
		wantLocalPath string
		wantIsBare    bool
		wantErr       bool
	}{
		{
			name:        "bare slug with default origin",
			input:       "expfly",
			wantKind:    TargetKindSlug,
			wantRepoURL: "https://r2ware.dev/git/expfly.git",
			wantOrigin:  "https://r2ware.dev",
			wantSlug:    "expfly",
		},
		{
			name:          "bare slug single char with custom origin",
			input:         "a",
			defaultOrigin: "https://Staging.R2WARE.dev:443/",
			wantKind:      TargetKindSlug,
			wantRepoURL:   "https://staging.r2ware.dev/git/a.git",
			wantOrigin:    "https://staging.r2ware.dev",
			wantSlug:      "a",
		},
		{
			name:          "bare slug with digits and hyphens and loopback http origin",
			input:         "0-my-site-2",
			defaultOrigin: "http://127.0.0.1:8080",
			wantKind:      TargetKindSlug,
			wantRepoURL:   "http://127.0.0.1:8080/git/0-my-site-2.git",
			wantOrigin:    "http://127.0.0.1:8080",
			wantSlug:      "0-my-site-2",
		},
		{
			name:        "https URL with .git",
			input:       "https://r2ware.dev/git/expfly.git",
			wantKind:    TargetKindHTTPS,
			wantRepoURL: "https://r2ware.dev/git/expfly.git",
			wantOrigin:  "https://r2ware.dev",
			wantSlug:    "expfly",
		},
		{
			name:        "https URL uppercase host default port and trailing slash",
			input:       "HTTPS://R2WARE.DEV:443/git/my-site/",
			wantKind:    TargetKindHTTPS,
			wantRepoURL: "https://r2ware.dev/git/my-site",
			wantOrigin:  "https://r2ware.dev",
			wantSlug:    "my-site",
		},
		{
			name:        "http loopback URL",
			input:       "http://127.0.0.1:3000/git/expfly.git",
			wantKind:    TargetKindHTTP,
			wantRepoURL: "http://127.0.0.1:3000/git/expfly.git",
			wantOrigin:  "http://127.0.0.1:3000",
			wantSlug:    "expfly",
		},
		{
			name:        "scp-style ssh URL",
			input:       "git@github.com:org/expfly.git",
			wantKind:    TargetKindSSH,
			wantRepoURL: "git@github.com:org/expfly.git",
			wantOrigin:  "",
			wantSlug:    "expfly",
		},
		{
			name:        "scp-style ssh URL uppercase host",
			input:       "git@R2WARE.DEV:git/expfly.git/",
			wantKind:    TargetKindSSH,
			wantRepoURL: "git@r2ware.dev:git/expfly.git",
			wantOrigin:  "",
			wantSlug:    "expfly",
		},
		{
			name:        "ssh scheme URL with default port 22",
			input:       "ssh://git@r2ware.dev:22/git/expfly.git",
			wantKind:    TargetKindSSH,
			wantRepoURL: "ssh://git@r2ware.dev/git/expfly.git",
			wantOrigin:  "",
			wantSlug:    "expfly",
		},
		{
			name:        "ssh scheme URL with custom port",
			input:       "ssh://git@r2ware.dev:2222/git/expfly",
			wantKind:    TargetKindSSH,
			wantRepoURL: "ssh://git@r2ware.dev:2222/git/expfly",
			wantOrigin:  "",
			wantSlug:    "expfly",
		},
		{
			name:          "local non-bare git directory",
			input:         localWorktree,
			wantKind:      TargetKindLocal,
			wantRepoURL:   localWorktree,
			wantOrigin:    "",
			wantSlug:      "my-workspace",
			wantLocalPath: localWorktree,
			wantIsBare:    false,
		},
		{
			name:          "local bare git repository",
			input:         localBare,
			wantKind:      TargetKindLocal,
			wantRepoURL:   localBare,
			wantOrigin:    "",
			wantSlug:      "expfly",
			wantLocalPath: localBare,
			wantIsBare:    true,
		},
		{
			name:          "file URL pointing to bare repo",
			input:         "file://" + localBare,
			wantKind:      TargetKindLocal,
			wantRepoURL:   localBare,
			wantOrigin:    "",
			wantSlug:      "expfly",
			wantLocalPath: localBare,
			wantIsBare:    true,
		},
		{
			name:    "empty input",
			input:   "   ",
			wantErr: true,
		},
		{
			name:    "invalid slug leading hyphen",
			input:   "-expfly",
			wantErr: true,
		},
		{
			name:    "invalid slug trailing hyphen",
			input:   "expfly-",
			wantErr: true,
		},
		{
			name:    "invalid slug uppercase",
			input:   "ExpFly",
			wantErr: true,
		},
		{
			name:    "invalid slug underscore",
			input:   "exp_fly",
			wantErr: true,
		},
		{
			name:    "https URL missing repo path",
			input:   "https://r2ware.dev/",
			wantErr: true,
		},
		{
			name:    "unsupported URL scheme",
			input:   "ftp://r2ware.dev/git/expfly.git",
			wantErr: true,
		},
		{
			name:    "scp URL missing path",
			input:   "git@r2ware.dev:",
			wantErr: true,
		},
		{
			name:          "slug with invalid default origin",
			input:         "expfly",
			defaultOrigin: "http://r2ware.dev",
			wantErr:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseRepoTarget(tc.input, tc.defaultOrigin)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseRepoTarget(%q) succeeded (%+v), want error", tc.input, got)
				}
				if !errors.Is(err, ErrInvalidRepoTarget) {
					t.Fatalf("error %v does not wrap ErrInvalidRepoTarget", err)
				}
				var gErr *Error
				if !errors.As(err, &gErr) || gErr.Code != CodeInvalidRepoTarget {
					t.Fatalf("expected structured gitx.Error with code %q, got %#v", CodeInvalidRepoTarget, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseRepoTarget(%q) unexpected error: %v", tc.input, err)
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.RepoURL != tc.wantRepoURL {
				t.Errorf("RepoURL = %q, want %q", got.RepoURL, tc.wantRepoURL)
			}
			if got.Origin != tc.wantOrigin {
				t.Errorf("Origin = %q, want %q", got.Origin, tc.wantOrigin)
			}
			if got.Slug != tc.wantSlug {
				t.Errorf("Slug = %q, want %q", got.Slug, tc.wantSlug)
			}
			if got.LocalPath != tc.wantLocalPath {
				t.Errorf("LocalPath = %q, want %q", got.LocalPath, tc.wantLocalPath)
			}
			if got.IsBare != tc.wantIsBare {
				t.Errorf("IsBare = %v, want %v", got.IsBare, tc.wantIsBare)
			}
		})
	}
}

func TestValidateBranchName(t *testing.T) {
	t.Parallel()

	valid := []string{
		"a",
		"ab",
		"a1",
		"preview",
		"holiday",
		"spring-2026",
		"a" + strings.Repeat("b", 31), // 32 chars (max)
		"a-" + strings.Repeat("0", 29) + "z",
	}
	for _, name := range valid {
		if err := ValidateBranchName(name); err != nil {
			t.Errorf("ValidateBranchName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		" preview",
		"preview ",
		"main",
		"live",
		"1preview",
		"-preview",
		"preview-",
		"Preview",
		"feat/holiday",
		"my_branch",
		"my.branch",
		"a" + strings.Repeat("b", 32), // 33 chars (too long)
	}
	for _, name := range invalid {
		err := ValidateBranchName(name)
		if err == nil {
			t.Errorf("ValidateBranchName(%q) succeeded, want error", name)
			continue
		}
		if !errors.Is(err, ErrInvalidBranchName) {
			t.Errorf("ValidateBranchName(%q) error %v does not wrap ErrInvalidBranchName", name, err)
		}
		var gErr *Error
		if !errors.As(err, &gErr) || gErr.Code != CodeInvalidBranchName {
			t.Errorf("ValidateBranchName(%q) expected code %q, got %#v", name, CodeInvalidBranchName, err)
		}
	}
}

func TestSameRepoURL(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	bare := filepath.Join(tmpDir, "expfly.git")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	samePairs := [][2]string{
		{"https://r2ware.dev/git/expfly.git", "https://r2ware.dev/git/expfly"},
		{"https://r2ware.dev/git/expfly.git", "HTTPS://R2WARE.DEV:443/git/expfly.git/"},
		{"https://user:secret@r2ware.dev/git/expfly.git", "https://r2ware.dev/git/expfly.git"},
		{"http://localhost:80/git/expfly.git", "http://localhost/git/expfly"},
		{"git@r2ware.dev:git/expfly.git", "ssh://git@r2ware.dev/git/expfly"},
		{"git@R2WARE.DEV:git/expfly.git", "ssh://git@r2ware.dev:22/git/expfly.git/"},
		{bare, "file://" + bare},
	}
	for _, pair := range samePairs {
		if !SameRepoURL(pair[0], pair[1]) {
			t.Errorf("SameRepoURL(%q, %q) = false, want true (norm: %q vs %q)",
				pair[0], pair[1], NormalizeRepoURL(pair[0]), NormalizeRepoURL(pair[1]))
		}
	}

	diffPairs := [][2]string{
		{"https://r2ware.dev/git/expfly.git", "https://r2ware.dev/git/other.git"},
		{"https://r2ware.dev/git/expfly.git", "https://example.com/git/expfly.git"},
		{"git@r2ware.dev:git/expfly.git", "https://r2ware.dev/git/expfly.git"},
		{bare, filepath.Join(tmpDir, "other.git")},
	}
	for _, pair := range diffPairs {
		if SameRepoURL(pair[0], pair[1]) {
			t.Errorf("SameRepoURL(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}
