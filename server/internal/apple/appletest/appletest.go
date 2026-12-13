// Package appletest stands in for Apple's sign-in keys in tests: it serves a
// JWKS with a locally generated RSA key and signs identity tokens with it.
package appletest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type Issuer struct {
	URL     string
	KeyID   string
	key     *rsa.PrivateKey
	Fetches atomic.Int32
}

func NewIssuer(t testing.TB) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	iss := &Issuer{KeyID: "test-key", key: key}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		iss.Fetches.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": iss.KeyID, "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	iss.URL = srv.URL
	return iss
}

// Claims for a token; zero fields get working defaults.
type Claims struct {
	Iss   string
	Aud   string
	Sub   string
	Email string
	Exp   time.Time
	Kid   string
}

// Token signs an identity token.
func (i *Issuer) Token(c Claims) string {
	if c.Iss == "" {
		c.Iss = "https://appleid.apple.com"
	}
	if c.Aud == "" {
		c.Aud = "com.nathancoleman.frames"
	}
	if c.Exp.IsZero() {
		c.Exp = time.Now().Add(10 * time.Minute)
	}
	if c.Kid == "" {
		c.Kid = i.KeyID
	}

	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signing := enc(map[string]string{"alg": "RS256", "kid": c.Kid}) + "." + enc(map[string]any{
		"iss": c.Iss, "aud": c.Aud, "sub": c.Sub, "email": c.Email,
		"exp": c.Exp.Unix(), "iat": time.Now().Unix(),
	})
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}
