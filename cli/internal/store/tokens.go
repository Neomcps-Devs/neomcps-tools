package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/zalando/go-keyring"
)

// Where a profile's tokens are (its storage key).
const (
	StorageKeychain = "keychain"
	StorageFile     = "file"
)

// KeychainService is the keychain service of every item neomcps stores.
const KeychainService = "neomcps"

// credentialsVersion is the version of credentials.json this code reads and writes.
const credentialsVersion = 1

// ErrNotFound is returned by TokenStore.Get when the item holds no tokens.
var ErrNotFound = errors.New("no tokens stored")

// Tokens is one sign-in's token pair, the JSON stored per item. String and GoString never show the tokens, so a
// value that reaches a log line or an error by accident stays secret.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	// ExpiresAt is the access token's expiry: the token response's expires_in added to the time it was received.
	ExpiresAt time.Time `json:"expires_at"`
}

// ValidFor reports whether the access token still works for at least d after now.
func (t Tokens) ValidFor(now time.Time, d time.Duration) bool {
	return t.AccessToken != "" && now.Add(d).Before(t.ExpiresAt)
}

// String describes t without its tokens.
func (t Tokens) String() string {
	return "tokens (redacted), access token valid until " + t.ExpiresAt.UTC().Format(time.RFC3339)
}

// GoString keeps %#v from printing the tokens.
func (t Tokens) GoString() string { return "store.Tokens{" + t.String() + "}" }

// Item names a profile's tokens: "<host> <org_id>", the keychain account and the credentials.json key.
func Item(host, orgID string) string { return host + " " + orgID }

// TokenStore keeps tokens by item. Set and Delete of the file store rewrite credentials.json: callers hold Dir.Lock
// around every change, as they do around every refresh.
type TokenStore interface {
	// Get returns the item's tokens, or ErrNotFound.
	Get(item string) (Tokens, error)
	// Set stores the item's tokens, replacing any.
	Set(item string, t Tokens) error
	// Delete removes the item's tokens; a missing item is not an error.
	Delete(item string) error
}

// Tokens returns the store a profile's storage names: StorageKeychain or StorageFile.
func (d Dir) Tokens(storage string) (TokenStore, error) {
	switch storage {
	case StorageKeychain:
		return keychainStore{}, nil
	case StorageFile:
		return fileStore{dir: d}, nil
	}
	return nil, fmt.Errorf("unknown token storage %q in %s: sign in again with neomcps login", storage,
		d.File(ConfigFile))
}

// keychainStore keeps each item in the operating system's keychain (macOS Keychain, Secret Service, Windows
// Credential Manager), service KeychainService.
type keychainStore struct{}

func (keychainStore) Get(item string) (Tokens, error) {
	v, err := keyring.Get(KeychainService, item)
	if errors.Is(err, keyring.ErrNotFound) {
		return Tokens{}, ErrNotFound
	}
	if err != nil {
		return Tokens{}, fmt.Errorf("reading the system keychain: %w", err)
	}
	var t Tokens
	if err := json.Unmarshal([]byte(v), &t); err != nil {
		return Tokens{}, fmt.Errorf("the keychain item %s %q is not neomcps tokens: %w", KeychainService, item, err)
	}
	return t, nil
}

func (keychainStore) Set(item string, t Tokens) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if err := keyring.Set(KeychainService, item, string(b)); err != nil {
		return fmt.Errorf("saving to the system keychain: %w", err)
	}
	return nil
}

func (keychainStore) Delete(item string) error {
	if err := keyring.Delete(KeychainService, item); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("deleting from the system keychain: %w", err)
	}
	return nil
}

// fileStore keeps every item in credentials.json, mode 0600, for machines without a keychain (--insecure-storage).
type fileStore struct {
	dir Dir
}

// credentials is credentials.json.
type credentials struct {
	Version int               `json:"version"`
	Items   map[string]Tokens `json:"items"`
}

// read loads credentials.json; a missing file is empty. A file that group or others may read is refused until its
// mode is fixed.
func (f fileStore) read() (credentials, error) {
	path := f.dir.File(CredentialsFile)
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return credentials{Version: credentialsVersion, Items: map[string]Tokens{}}, nil
	}
	if err != nil {
		return credentials{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return credentials{}, fmt.Errorf("%s can be read by other users (mode %04o): run chmod 600 %s", path,
			fi.Mode().Perm(), path)
	}
	b, err := f.dir.readFile(CredentialsFile)
	if err != nil {
		return credentials{}, err
	}
	var c credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return credentials{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if c.Version != credentialsVersion {
		return credentials{}, fmt.Errorf("%s has version %d; this neomcps reads version %d", path, c.Version,
			credentialsVersion)
	}
	if c.Items == nil {
		c.Items = map[string]Tokens{}
	}
	return c, nil
}

func (f fileStore) write(c credentials) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return f.dir.writeAtomic(CredentialsFile, append(b, '\n'))
}

func (f fileStore) Get(item string) (Tokens, error) {
	c, err := f.read()
	if err != nil {
		return Tokens{}, err
	}
	t, ok := c.Items[item]
	if !ok {
		return Tokens{}, ErrNotFound
	}
	return t, nil
}

func (f fileStore) Set(item string, t Tokens) error {
	c, err := f.read()
	if err != nil {
		return err
	}
	c.Items[item] = t
	return f.write(c)
}

func (f fileStore) Delete(item string) error {
	c, err := f.read()
	if err != nil {
		return err
	}
	if _, ok := c.Items[item]; !ok {
		return nil
	}
	delete(c.Items, item)
	return f.write(c)
}
