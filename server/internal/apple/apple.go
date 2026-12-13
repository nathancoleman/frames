// Package apple verifies Sign in with Apple identity tokens.
package apple

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	Issuer         = "https://appleid.apple.com"
	DefaultJWKSURL = "https://appleid.apple.com/auth/keys"
	// refetchGap stops a stream of tokens with made-up key ids from making a
	// request to Apple each.
	refetchGap = 30 * time.Second
)

var ErrInvalid = errors.New("invalid identity token")

// Claims are the parts of an identity token the server uses.
type Claims struct {
	Subject string
	Email   string
}

// Verifier checks identity tokens with Apple's public keys, which it caches
// and fetches again when a token names a key it doesn't know.
type Verifier struct {
	Audience string
	JWKSURL  string
	Client   *http.Client
	Now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func NewVerifier(audience string) *Verifier {
	return &Verifier{Audience: audience, JWKSURL: DefaultJWKSURL,
		Client: &http.Client{Timeout: 10 * time.Second}, Now: time.Now}
}

// Verify checks the token's RS256 signature, issuer, audience and expiry.
func (v *Verifier) Verify(ctx context.Context, token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, fmt.Errorf("%w: not a JWT", ErrInvalid)
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &header); err != nil {
		return Claims{}, err
	}
	if header.Alg != "RS256" {
		return Claims{}, fmt.Errorf("%w: algorithm %q", ErrInvalid, header.Alg)
	}

	key, err := v.key(ctx, header.Kid)
	if err != nil {
		return Claims{}, err
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: signature encoding", ErrInvalid)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return Claims{}, fmt.Errorf("%w: bad signature", ErrInvalid)
	}

	var claims struct {
		Iss   string          `json:"iss"`
		Aud   json.RawMessage `json:"aud"`
		Exp   json.Number     `json:"exp"`
		Sub   string          `json:"sub"`
		Email string          `json:"email"`
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return Claims{}, err
	}
	if claims.Iss != Issuer {
		return Claims{}, fmt.Errorf("%w: issuer %q", ErrInvalid, claims.Iss)
	}
	if !audienceMatches(claims.Aud, v.Audience) {
		return Claims{}, fmt.Errorf("%w: audience %s", ErrInvalid, claims.Aud)
	}
	exp, err := claims.Exp.Int64()
	if err != nil {
		return Claims{}, fmt.Errorf("%w: no expiry", ErrInvalid)
	}
	if !v.Now().Before(time.Unix(exp, 0)) {
		return Claims{}, fmt.Errorf("%w: expired", ErrInvalid)
	}
	if claims.Sub == "" {
		return Claims{}, fmt.Errorf("%w: no subject", ErrInvalid)
	}

	return Claims{Subject: claims.Sub, Email: claims.Email}, nil
}

func decodePart(part string, out any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return fmt.Errorf("%w: encoding", ErrInvalid)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: JSON", ErrInvalid)
	}
	return nil
}

func audienceMatches(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		for _, a := range many {
			if a == want {
				return true
			}
		}
	}
	return false
}

func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	if v.keys != nil && v.Now().Sub(v.fetchedAt) < refetchGap {
		return nil, fmt.Errorf("%w: unknown key %q", ErrInvalid, kid)
	}

	keys, err := v.fetch(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch Apple's keys: %w", err)
	}
	v.keys, v.fetchedAt = keys, v.Now()

	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("%w: unknown key %q", ErrInvalid, kid)
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.JWKSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}

	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}

	return keys, nil
}
