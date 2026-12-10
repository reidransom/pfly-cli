package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeOrigin(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "", want: DefaultOrigin},
		{raw: "   ", want: DefaultOrigin},
		{raw: "https://r2ware.dev", want: "https://r2ware.dev"},
		{raw: "HTTPS://R2Ware.Dev:443/git/expfly.git?a=1#frag", want: "https://r2ware.dev"},
		{raw: "https://r2ware.dev:8443/git/expfly.git", want: "https://r2ware.dev:8443"},
		{raw: "http://127.0.0.1:3000/git/site.git", want: "http://127.0.0.1:3000"},
		{raw: "http://localhost:8080/", want: "http://localhost:8080"},
		{raw: "http://localhost:80/foo", want: "http://localhost"},
		{raw: "http://[::1]:8080/repo", want: "http://[::1]:8080"},
		{raw: "http://r2ware.dev", wantErr: true},
		{raw: "http://example.com:8080", wantErr: true},
		{raw: "ftp://r2ware.dev", wantErr: true},
		{raw: "ssh://git@r2ware.dev/expfly.git", wantErr: true},
		{raw: "r2ware.dev", wantErr: true},
		{raw: "https://", wantErr: true},
		{raw: "://bad", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := NormalizeOrigin(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeOrigin(%q) = %q, want error", tc.raw, got)
				}
				if !errors.Is(err, ErrInvalidOrigin) {
					t.Errorf("NormalizeOrigin(%q) err = %v, want ErrInvalidOrigin", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeOrigin(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("NormalizeOrigin(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestStorePath(t *testing.T) {
	p, err := StorePath("/home/alice", "/custom/state")
	if err != nil {
		t.Fatalf("StorePath with XDG_STATE_HOME error: %v", err)
	}
	want := filepath.Join("/custom/state", "pfly", "auth.json")
	if p != want {
		t.Errorf("StorePath = %q, want %q", p, want)
	}

	p, err = StorePath("/home/alice", "")
	if err != nil {
		t.Fatalf("StorePath fallback error: %v", err)
	}
	want = filepath.Join("/home/alice", ".local", "state", "pfly", "auth.json")
	if p != want {
		t.Errorf("StorePath fallback = %q, want %q", p, want)
	}
}

func TestStoreRoundTripPermissionsAndAtomicWrite(t *testing.T) {
	tmp := t.TempDir()
	storePath, err := StorePath(tmp, filepath.Join(tmp, "xdg-state"))
	if err != nil {
		t.Fatalf("StorePath error: %v", err)
	}
	store := NewStore(storePath)

	// Missing file initializes cleanly to version 1 with empty accounts map.
	initial, err := store.Load()
	if err != nil {
		t.Fatalf("Load missing file error: %v", err)
	}
	if initial.Version != StoreVersion {
		t.Errorf("initial.Version = %d, want %d", initial.Version, StoreVersion)
	}
	if initial.Accounts == nil || len(initial.Accounts) != 0 {
		t.Errorf("initial.Accounts = %#v, want empty non-nil map", initial.Accounts)
	}

	ts := time.Date(2026, 12, 10, 16, 0, 0, 123456000, time.FixedZone("EST", -5*3600))
	if err := store.Upsert("HTTPS://R2Ware.Dev/git/expfly.git", Account{
		Name:      "Reid Ransom",
		Email:     "reid@example.com",
		Scope:     ScopePreview,
		UpdatedAt: ts,
	}); err != nil {
		t.Fatalf("Upsert error: %v", err)
	}

	// Verify directory permissions (0700) and file permissions (0600).
	dirInfo, err := os.Stat(filepath.Dir(storePath))
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if gotPerm := dirInfo.Mode().Perm(); gotPerm != 0o700 {
		t.Errorf("dir perm = %04o, want 0700", gotPerm)
	}

	fileInfo, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if gotPerm := fileInfo.Mode().Perm(); gotPerm != 0o600 {
		t.Errorf("file perm = %04o, want 0600", gotPerm)
	}

	// Verify no temp files remain after atomic rename.
	entries, err := os.ReadDir(filepath.Dir(storePath))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "auth.json" {
		t.Errorf("unexpected files in store dir: %v", entries)
	}

	// Verify raw JSON only contains version and non-secret account fields.
	raw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatalf("read raw auth.json: %v", err)
	}
	if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "token") {
		t.Errorf("auth.json must not contain secret fields: %s", string(raw))
	}

	// Round-trip load.
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if loaded.Version != StoreVersion {
		t.Errorf("loaded.Version = %d, want %d", loaded.Version, StoreVersion)
	}
	acct, ok := loaded.Accounts["https://r2ware.dev"]
	if !ok {
		t.Fatalf("expected account for https://r2ware.dev in %+v", loaded.Accounts)
	}
	if acct.Name != "Reid Ransom" || acct.Email != "reid@example.com" || acct.Scope != ScopePreview {
		t.Errorf("unexpected account: %+v", acct)
	}
	wantUTC := ts.UTC().Truncate(time.Second)
	if !acct.UpdatedAt.Equal(wantUTC) {
		t.Errorf("UpdatedAt = %v, want %v", acct.UpdatedAt, wantUTC)
	}

	// Add a second origin and verify removing the first preserves the second.
	if err := store.Upsert("http://127.0.0.1:3000", Account{
		Name:      "Local Tester",
		Email:     "local@example.com",
		Scope:     ScopePublish,
		UpdatedAt: wantUTC,
	}); err != nil {
		t.Fatalf("second Upsert error: %v", err)
	}

	removed, err := store.Remove("https://r2ware.dev")
	if err != nil || !removed {
		t.Fatalf("first Remove = (%v, %v), want (true, nil)", removed, err)
	}

	// Removing again is idempotent.
	removed, err = store.Remove("https://r2ware.dev")
	if err != nil || removed {
		t.Fatalf("second Remove = (%v, %v), want (false, nil)", removed, err)
	}

	// Second origin remains intact.
	other, exists, err := store.Get("http://127.0.0.1:3000")
	if err != nil || !exists || other.Scope != ScopePublish {
		t.Fatalf("expected other origin preserved, got (%+v, %v, %v)", other, exists, err)
	}
}

func TestStoreErrorsOnUnsupportedVersionAndCorruptJSON(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "auth.json")
	store := NewStore(path)

	if err := os.WriteFile(path, []byte(`{"version":99,"accounts":{}}`), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := store.Load(); err == nil || !strings.Contains(err.Error(), "unsupported auth store version") {
		t.Errorf("expected unsupported version error, got %v", err)
	}

	if err := os.WriteFile(path, []byte(`{not-json`), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := store.Load(); err == nil {
		t.Errorf("expected parse error for corrupt JSON")
	}
}

func TestStoreRemoveMissingFileIsIdempotent(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "state", "pfly", "auth.json")
	store := NewStore(storePath)

	removed, err := store.Remove(DefaultOrigin)
	if err != nil || removed {
		t.Fatalf("Remove on missing file = (%v, %v), want (false, nil)", removed, err)
	}
	if _, err := os.Stat(storePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Remove on missing file should not create auth.json, stat err = %v", err)
	}
}
