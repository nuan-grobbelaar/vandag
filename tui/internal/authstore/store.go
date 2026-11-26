// Package authstore keeps the signed-in token per server: in the OS keychain
// when it is usable, otherwise in a 0600 file under the user config dir.
package authstore

import (
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const (
	keyringService = "vandag-tui"
	probeAccount   = "__vandag_probe__"
)

// ErrNotFound is returned by Load when no credentials are saved for the server.
var ErrNotFound = errors.New("authstore: no saved credentials for this server")

// Creds is one server's sign-in. Server is the account key (the server URL).
type Creds struct {
	Server, Token string
}

// Store persists credentials keyed by server URL.
type Store interface {
	Load(server string) (Creds, error) // ErrNotFound when absent
	Save(c Creds) error
	// Delete removes the server's credentials. It returns nil when none exist.
	Delete(server string) error
}

// New returns the keychain store when the OS keychain responds, else the file
// store at DefaultPath.
func New() (Store, error) {
	path, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	return newWithPath(path), nil
}

func newWithPath(path string) Store {
	if keychainUsable() {
		return keyringStore{}
	}
	return &FileStore{Path: path}
}

// keychainUsable probes the keychain. A missing probe item means the keychain
// is reachable; any other error means it is not.
func keychainUsable() bool {
	_, err := keyring.Get(keyringService, probeAccount)
	return err == nil || errors.Is(err, keyring.ErrNotFound)
}

type keyringStore struct{}

func validate(c Creds) error {
	if c.Server == "" || c.Token == "" {
		return errors.New("authstore: server and token are required")
	}
	return nil
}

func (keyringStore) Load(server string) (Creds, error) {
	tok, err := keyring.Get(keyringService, server)
	if errors.Is(err, keyring.ErrNotFound) {
		return Creds{}, ErrNotFound
	}
	if err != nil {
		return Creds{}, fmt.Errorf("authstore: read keychain: %w", err)
	}
	return Creds{Server: server, Token: tok}, nil
}

func (keyringStore) Save(c Creds) error {
	if err := validate(c); err != nil {
		return err
	}
	if err := keyring.Set(keyringService, c.Server, c.Token); err != nil {
		return fmt.Errorf("authstore: write keychain: %w", err)
	}
	return nil
}

func (keyringStore) Delete(server string) error {
	err := keyring.Delete(keyringService, server)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("authstore: delete from keychain: %w", err)
	}
	return nil
}
