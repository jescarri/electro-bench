// Package auth keeps the named tokens that give access to the jig. Only their hashes are stored.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"
)

// Token is a stored token. The token itself is random with 256 bits, so a plain SHA-256 cannot be reversed.
type Token struct {
	Name    string    `json:"name"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
}

// Store is a file of tokens. It is read again on every use, so a change on the Pi works at once.
type Store struct{ Path string }

var tokenName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Create adds a token and returns it. It cannot be shown again.
func (s Store) Create(name string) (string, error) {
	if !tokenName.MatchString(name) {
		return "", fmt.Errorf("token name %q: use letters, digits, dot, dash and underscore, at most 64", name)
	}
	var b [32]byte
	_, _ = rand.Read(b[:]) // never fails: crypto/rand stops the program instead
	token := "jig_" + base64.RawURLEncoding.EncodeToString(b[:])
	err := s.change(func(list []Token) ([]Token, error) {
		if slices.ContainsFunc(list, func(t Token) bool { return t.Name == name }) {
			return nil, fmt.Errorf("a token named %q exists already; revoke it first", name)
		}
		return append(list, Token{Name: name, SHA256: hash(token), Created: time.Now().UTC().Truncate(time.Second)}), nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// Revoke removes a token.
func (s Store) Revoke(name string) error {
	return s.change(func(list []Token) ([]Token, error) {
		i := slices.IndexFunc(list, func(t Token) bool { return t.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("there is no token named %q", name)
		}
		return slices.Delete(list, i, i+1), nil
	})
}

// List returns the stored tokens. No file means no tokens.
func (s Store) List() ([]Token, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Token
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", s.Path, err)
	}
	return list, nil
}

// Check returns the name of a valid token.
func (s Store) Check(token string) (name string, ok bool, err error) {
	list, err := s.List()
	if err != nil {
		return "", false, err
	}
	h := []byte(hash(token))
	for _, t := range list {
		if subtle.ConstantTimeCompare(h, []byte(t.SHA256)) == 1 {
			name, ok = t.Name, true
		}
	}
	return name, ok, nil
}

func (s Store) change(edit func([]Token) ([]Token, error)) error {
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(s.Path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	list, err := s.List()
	if err != nil {
		return err
	}
	if list, err = edit(list); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tokens-*") // mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(append(b, '\n'))
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path)
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
