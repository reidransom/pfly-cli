package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// StoreVersion is the current schema version of auth.json.
	StoreVersion = 1

	// ScopePreview indicates a session authorized for preview work only.
	ScopePreview = "preview"

	// ScopePublish indicates a session authorized for both preview and Live Website publishing.
	ScopePublish = "publish"

	// ScopeUnknown indicates the credential helper did not report a session scope.
	ScopeUnknown = "unknown"

	storeDirPerm  = 0o700
	storeFilePerm = 0o600
)

// Account stores non-secret identity and scope metadata for a single authenticated origin.
// It intentionally contains no tokens, passwords, workspace maps, or deployment records.
type Account struct {
	Name      string    `json:"name,omitempty"`
	Email     string    `json:"email,omitempty"`
	Scope     string    `json:"scope"`
	UpdatedAt time.Time `json:"updated_at"`
}

// StoreData is the versioned root JSON object stored in auth.json.
type StoreData struct {
	Version  int                `json:"version"`
	Accounts map[string]Account `json:"accounts"`
}

// Store manages atomic persistence of non-secret auth metadata in XDG state.
type Store struct {
	Path string
}

// StorePath resolves the XDG state file path:
// ${XDG_STATE_HOME:-$HOME/.local/state}/pfly/auth.json.
func StorePath(homeDir, xdgStateHome string) (string, error) {
	if trimmed := strings.TrimSpace(xdgStateHome); trimmed != "" {
		return filepath.Join(trimmed, "pfly", "auth.json"), nil
	}
	home := strings.TrimSpace(homeDir)
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("cannot determine auth store path: HOME directory is not set")
		}
	}
	return filepath.Join(home, ".local", "state", "pfly", "auth.json"), nil
}

// NewStore creates a Store backed by path.
func NewStore(path string) *Store {
	return &Store{Path: path}
}

// Load reads and validates auth.json. If the file does not exist, Load returns an initialized
// empty StoreData without error.
func (s *Store) Load() (StoreData, error) {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return StoreData{}, errors.New("auth store path is not configured")
	}

	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newEmptyStoreData(), nil
		}
		return StoreData{}, fmt.Errorf("read auth store %s: %w", s.Path, err)
	}

	if len(strings.TrimSpace(string(raw))) == 0 {
		return newEmptyStoreData(), nil
	}

	var data StoreData
	if err := json.Unmarshal(raw, &data); err != nil {
		return StoreData{}, fmt.Errorf("parse auth store %s: %w", s.Path, err)
	}

	if data.Version == 0 {
		data.Version = StoreVersion
	} else if data.Version != StoreVersion {
		return StoreData{}, fmt.Errorf("unsupported auth store version %d in %s", data.Version, s.Path)
	}

	if data.Accounts == nil {
		data.Accounts = make(map[string]Account)
	}

	return data, nil
}

// Save atomically writes data to auth.json with 0700 directory and 0600 file permissions.
func (s *Store) Save(data StoreData) error {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return errors.New("auth store path is not configured")
	}

	if data.Version == 0 {
		data.Version = StoreVersion
	} else if data.Version != StoreVersion {
		return fmt.Errorf("unsupported auth store version %d", data.Version)
	}
	if data.Accounts == nil {
		data.Accounts = make(map[string]Account)
	}

	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, storeDirPerm); err != nil {
		return fmt.Errorf("create auth store directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, storeDirPerm); err != nil {
		return fmt.Errorf("set permissions on auth store directory %s: %w", dir, err)
	}

	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("encode auth store: %w", err)
	}
	encoded = append(encoded, '\n')

	tmpFile, err := os.CreateTemp(dir, ".auth-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp auth store file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmpFile.Chmod(storeFilePerm); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp auth store file: %w", err)
	}
	if _, err := tmpFile.Write(encoded); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp auth store file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp auth store file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp auth store file: %w", err)
	}

	if err := os.Rename(tmpPath, s.Path); err != nil {
		return fmt.Errorf("replace auth store %s: %w", s.Path, err)
	}
	cleanup = false
	return nil
}

// Get retrieves the stored account metadata for origin, if present.
func (s *Store) Get(origin string) (Account, bool, error) {
	normOrigin, err := NormalizeOrigin(origin)
	if err != nil {
		return Account{}, false, err
	}
	data, err := s.Load()
	if err != nil {
		return Account{}, false, err
	}
	acct, ok := data.Accounts[normOrigin]
	return acct, ok, nil
}

// Upsert writes or updates the non-secret account metadata for origin.
func (s *Store) Upsert(origin string, account Account) error {
	normOrigin, err := NormalizeOrigin(origin)
	if err != nil {
		return err
	}
	data, err := s.Load()
	if err != nil {
		return err
	}
	account.Scope = normalizeScope(account.Scope)
	if !account.UpdatedAt.IsZero() {
		account.UpdatedAt = account.UpdatedAt.UTC().Truncate(time.Second)
	}
	data.Accounts[normOrigin] = account
	return s.Save(data)
}

// Remove deletes origin from auth.json. It succeeds idempotently when the file
// or origin entry does not exist.
func (s *Store) Remove(origin string) (bool, error) {
	normOrigin, err := NormalizeOrigin(origin)
	if err != nil {
		return false, err
	}
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return false, errors.New("auth store path is not configured")
	}

	if _, err := os.Stat(s.Path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("stat auth store %s: %w", s.Path, err)
	}

	data, err := s.Load()
	if err != nil {
		return false, err
	}
	if _, exists := data.Accounts[normOrigin]; !exists {
		return false, nil
	}

	delete(data.Accounts, normOrigin)
	if err := s.Save(data); err != nil {
		return false, err
	}
	return true, nil
}

func newEmptyStoreData() StoreData {
	return StoreData{
		Version:  StoreVersion,
		Accounts: make(map[string]Account),
	}
}

func normalizeScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ScopePreview:
		return ScopePreview
	case ScopePublish:
		return ScopePublish
	default:
		return ScopeUnknown
	}
}
