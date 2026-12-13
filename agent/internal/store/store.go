// Package store keeps the frame's files in the data directory: identity, saved Wi-Fi, the last
// state from the server, queued events and the photo cache.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Store struct {
	Dir string
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.Dir, name) }

// WriteJSON writes v atomically with the given mode.
func (s *Store) WriteJSON(name string, v any, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(s.path(name), b, mode)
}

// ReadJSON reads name into v; os.ErrNotExist if missing.
func (s *Store) ReadJSON(name string, v any) error {
	b, err := os.ReadFile(s.path(name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (s *Store) Remove(name string) error {
	err := os.Remove(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// WriteAtomic writes via a temp file, fsync and rename, so a power cut leaves the old or the
// new file, never half of one.
func WriteAtomic(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Identity is made once, at first boot.
type Identity struct {
	FrameID  string `json:"frameId"`
	Secret   string `json:"secret"`   // 32 bytes, hex
	ClaimKey string `json:"claimKey"` // 16 bytes, base32
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func randBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return b, err
}

func NewIdentity() (Identity, error) {
	id, err := randBytes(10)
	if err != nil {
		return Identity{}, err
	}
	sec, err := randBytes(32)
	if err != nil {
		return Identity{}, err
	}
	key, err := randBytes(16)
	if err != nil {
		return Identity{}, err
	}
	return Identity{FrameID: b32.EncodeToString(id), Secret: hex.EncodeToString(sec), ClaimKey: b32.EncodeToString(key)}, nil
}

// ClaimKeyHash is what hello sends: sha256 hex of the claim key.
func (id Identity) ClaimKeyHash() string {
	h := sha256.Sum256([]byte(id.ClaimKey))
	return hex.EncodeToString(h[:])
}

// HotspotSSID is "Frame-" and the first four characters of the frame ID.
func (id Identity) HotspotSSID() string { return "Frame-" + strings.ToUpper(id.FrameID[:4]) }

// LoadIdentity reads identity.json, creating it on first run.
func (s *Store) LoadIdentity() (Identity, bool, error) {
	var id Identity
	err := s.ReadJSON("identity.json", &id)
	if err == nil {
		if id.FrameID == "" || len(id.Secret) != 64 || id.ClaimKey == "" {
			return id, false, fmt.Errorf("identity.json is incomplete; refusing to replace it")
		}
		return id, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return id, false, err
	}
	if id, err = NewIdentity(); err != nil {
		return id, false, err
	}
	return id, true, s.WriteJSON("identity.json", id, 0o600)
}

// WiFiCreds is the saved network.
type WiFiCreds struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
}

func (s *Store) LoadWiFi() *WiFiCreds {
	var c WiFiCreds
	if s.ReadJSON("wifi.json", &c) != nil || c.SSID == "" {
		return nil
	}
	return &c
}

func (s *Store) SaveWiFi(c WiFiCreds) error { return s.WriteJSON("wifi.json", c, 0o600) }

func (s *Store) ForgetWiFi() error { return s.Remove("wifi.json") }

// HotspotPassphrase makes a random 8-character WPA2 passphrase, easy to type by hand if the
// QR code can't be scanned.
func HotspotPassphrase() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b, _ := randBytes(8)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
