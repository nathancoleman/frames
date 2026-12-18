// Package update checks a signed frame agent release: the server hands frames a build, and only
// a build signed with the key on Nathan's Mac (PublicKey here) and newer than the running one
// is installed.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
)

// Release is what GET /frame/v1/update returns.
type Release struct {
	Build     int    `json:"build"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"`
}

// Message is what the release key signs: the build number and the binary's hash together, so a
// signature can't be moved to another binary or replayed as a different build.
func Message(build int, sha string) []byte {
	return []byte("frames-agent\x00" + strconv.Itoa(build) + "\x00" + sha)
}

// Verify checks that data is the release, signed by key, and newer than have.
func Verify(key ed25519.PublicKey, r Release, data []byte, have int) error {
	if r.Build <= have {
		return fmt.Errorf("build %d isn't newer than %d", r.Build, have)
	}
	if int64(len(data)) != r.Size {
		return fmt.Errorf("got %d bytes, want %d", len(data), r.Size)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != r.SHA256 {
		return errors.New("sha256 doesn't match")
	}
	sig, err := base64.StdEncoding.DecodeString(r.Signature)
	if err != nil || !ed25519.Verify(key, Message(r.Build, r.SHA256), sig) {
		return errors.New("bad signature")
	}
	return nil
}
