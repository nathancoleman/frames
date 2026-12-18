package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func signed(t *testing.T, priv ed25519.PrivateKey, build int, data []byte) Release {
	sum := sha256.Sum256(data)
	r := Release{Build: build, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	r.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, Message(build, r.SHA256)))
	return r
}

func TestVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	data := []byte("agent build 12")
	good := signed(t, priv, 12, data)
	if err := Verify(pub, good, data, 11); err != nil {
		t.Fatalf("good release refused: %v", err)
	}
	cases := map[string]struct {
		r    Release
		data []byte
		have int
	}{
		"not newer":         {good, data, 12},
		"older":             {good, data, 20},
		"changed binary":    {good, []byte("agent build 13"), 11},
		"wrong key":         {signed(t, other, 12, data), data, 11},
		"build swapped":     {func() Release { r := good; r.Build = 99; return r }(), data, 11},
		"hash swapped":      {func() Release { r := signed(t, priv, 12, []byte("x")); r.Size = int64(len(data)); return r }(), data, 11},
		"garbage signature": {func() Release { r := good; r.Signature = "!!"; return r }(), data, 11},
	}
	for name, c := range cases {
		if err := Verify(pub, c.r, c.data, c.have); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBuiltInKey(t *testing.T) {
	if len(PublicKey) != ed25519.PublicKeySize {
		t.Fatal("no update key built in")
	}
}
