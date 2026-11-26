package authstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	dirPerm  fs.FileMode = 0o700
	filePerm fs.FileMode = 0o600
)

// DefaultPath is os.UserConfigDir()/vandag/auth.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("authstore: locate config dir: %w", err)
	}
	return filepath.Join(dir, "vandag", "auth.json"), nil
}

// FileStore keeps all servers' tokens in one JSON file. The directory is
// 0700 and the file 0600. Writes go to a temp file that is renamed into
// place. Load and Save refuse a file whose permissions are looser than 0600.
type FileStore struct {
	Path string
}

// fileDoc is the on-disk shape: {"servers": {"<server URL>": "<token>"}}.
type fileDoc struct {
	Servers map[string]string `json:"servers"`
}

// NewFileStore returns a FileStore at path.
func NewFileStore(path string) *FileStore {
	return &FileStore{Path: path}
}

// read returns the document, or an empty one when the file does not exist.
func (f *FileStore) read() (fileDoc, error) {
	doc := fileDoc{Servers: map[string]string{}}
	file, err := os.Open(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, fmt.Errorf("authstore: open %s: %w", f.Path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return doc, fmt.Errorf("authstore: stat %s: %w", f.Path, err)
	}
	if perm := info.Mode().Perm(); perm&^filePerm != 0 {
		return doc, fmt.Errorf("authstore: %s has permissions %04o; refusing to use it (chmod 600 or remove it)", f.Path, perm)
	}

	data, err := io.ReadAll(file)
	if err != nil {
		return doc, fmt.Errorf("authstore: read %s: %w", f.Path, err)
	}
	if len(data) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		// Do not include the file contents in the error: they hold a token.
		return fileDoc{}, fmt.Errorf("authstore: %s is not valid JSON", f.Path)
	}
	if doc.Servers == nil {
		doc.Servers = map[string]string{}
	}
	return doc, nil
}

// write replaces the file atomically with a 0600 temp file.
func (f *FileStore) write(doc fileDoc) (err error) {
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("authstore: create %s: %w", dir, err)
	}
	if err := os.Chmod(dir, dirPerm); err != nil { // tighten a directory that already existed
		return fmt.Errorf("authstore: secure %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".auth-*.tmp")
	if err != nil {
		return fmt.Errorf("authstore: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if err = tmp.Chmod(filePerm); err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, f.Path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("authstore: replace %s: %w", f.Path, err)
	}
	return nil
}

func (f *FileStore) Load(server string) (Creds, error) {
	doc, err := f.read()
	if err != nil {
		return Creds{}, err
	}
	tok, ok := doc.Servers[server]
	if !ok {
		return Creds{}, ErrNotFound
	}
	return Creds{Server: server, Token: tok}, nil
}

func (f *FileStore) Save(c Creds) error {
	if err := validate(c); err != nil {
		return err
	}
	doc, err := f.read()
	if err != nil {
		return err
	}
	doc.Servers[c.Server] = c.Token
	return f.write(doc)
}

func (f *FileStore) Delete(server string) error {
	doc, err := f.read()
	if err != nil {
		return err
	}
	if _, ok := doc.Servers[server]; !ok {
		return nil
	}
	delete(doc.Servers, server)
	return f.write(doc)
}
