// Package store keeps what `neomcps login` saves (spec/credentials.md): the profiles in config.toml, the tokens in
// the system keychain or, with --insecure-storage, in credentials.json, and the lock that gives every refresh one
// owner. Everything lives in one configuration directory.
package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// EnvConfigHome is the XDG variable that moves the configuration directory.
const EnvConfigHome = "XDG_CONFIG_HOME"

// File names inside the configuration directory.
const (
	ConfigFile      = "config.toml"
	CredentialsFile = "credentials.json"
	LockFile        = "refresh.lock"
)

// lockPoll is how often Lock tries again while another process holds the lock.
const lockPoll = 20 * time.Millisecond

// Dir is the configuration directory: $XDG_CONFIG_HOME/neomcps when XDG_CONFIG_HOME is an absolute path, otherwise
// ~/.config/neomcps, on every operating system.
type Dir struct {
	path string
}

// FindDir locates the configuration directory without creating it. getenv reads the environment and home returns the
// user's home directory (os.UserHomeDir).
func FindDir(getenv func(string) string, home func() (string, error)) (Dir, error) {
	if x := getenv(EnvConfigHome); x != "" && filepath.IsAbs(x) {
		return Dir{path: filepath.Join(x, "neomcps")}, nil
	}
	h, err := home()
	if err != nil {
		return Dir{}, fmt.Errorf("finding the configuration directory: %w", err)
	}
	return Dir{path: filepath.Join(h, ".config", "neomcps")}, nil
}

// NewDir is the configuration directory at path (tests).
func NewDir(path string) Dir { return Dir{path: path} }

// Path is the directory's path.
func (d Dir) Path() string { return d.path }

// File is the path of name inside the directory.
func (d Dir) File(name string) string { return filepath.Join(d.path, name) }

// ensure creates the directory with mode 0700 when it does not exist; an existing directory keeps its mode.
func (d Dir) ensure() error {
	if err := os.MkdirAll(d.path, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", d.path, err)
	}
	return nil
}

// Lock takes the exclusive lock on refresh.lock, waiting while another process holds it, until ctx ends. Every change
// to the directory's files and every refresh happens under it: refresh tokens rotate, and two processes renewing the
// same one would end the sign-in. unlock releases it.
func (d Dir) Lock(ctx context.Context) (unlock func(), err error) {
	if err := d.ensure(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(d.File(LockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the refresh lock: %w", err)
	}
	for {
		ok, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("taking the refresh lock %s: %w", f.Name(), err)
		}
		if ok {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}
		t := time.NewTimer(lockPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			_ = f.Close()
			return nil, fmt.Errorf("waiting for the refresh lock %s: %w", f.Name(), ctx.Err())
		case <-t.C:
		}
	}
}

// writeAtomic replaces name in the directory with data, mode 0600: a temporary file in the same directory, synced,
// then renamed over the old one, so a reader sees the old file or the new one and never a part.
func (d Dir) writeAtomic(name string, data []byte) (err error) {
	if err := d.ensure(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(d.path, "."+name+"-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), d.File(name)); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	return nil
}

// readFile reads name in the directory; a missing file is (nil, nil).
func (d Dir) readFile(name string) ([]byte, error) {
	b, err := os.ReadFile(d.File(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", d.File(name), err)
	}
	return b, nil
}
