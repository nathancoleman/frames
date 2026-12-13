package apple_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nathancoleman/frames/server/internal/apple"
	"github.com/nathancoleman/frames/server/internal/apple/appletest"
)

func newVerifier(iss *appletest.Issuer) *apple.Verifier {
	v := apple.NewVerifier("com.nathancoleman.frames")
	v.JWKSURL = iss.URL
	return v
}

func TestVerify(t *testing.T) {
	iss := appletest.NewIssuer(t)
	v := newVerifier(iss)

	claims, err := v.Verify(t.Context(), iss.Token(appletest.Claims{Sub: "001.abc", Email: "n@example.com"}))
	require.NoError(t, err)
	assert.Equal(t, apple.Claims{Subject: "001.abc", Email: "n@example.com"}, claims)

	// The keys are cached.
	_, err = v.Verify(t.Context(), iss.Token(appletest.Claims{Sub: "001.abc"}))
	require.NoError(t, err)
	assert.EqualValues(t, 1, iss.Fetches.Load())
}

func TestVerifyRejects(t *testing.T) {
	iss := appletest.NewIssuer(t)
	other := appletest.NewIssuer(t)

	for name, token := range map[string]string{
		"bad audience":   iss.Token(appletest.Claims{Sub: "x", Aud: "com.example.other"}),
		"expired":        iss.Token(appletest.Claims{Sub: "x", Exp: time.Now().Add(-time.Minute)}),
		"bad issuer":     iss.Token(appletest.Claims{Sub: "x", Iss: "https://example.com"}),
		"no subject":     iss.Token(appletest.Claims{}),
		"other key":      other.Token(appletest.Claims{Sub: "x"}),
		"not a JWT":      "nope",
		"tampered claim": iss.Token(appletest.Claims{Sub: "x"})[:40] + "x" + iss.Token(appletest.Claims{Sub: "x"})[41:],
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newVerifier(iss).Verify(t.Context(), token)
			assert.ErrorIs(t, err, apple.ErrInvalid)
		})
	}
}

func TestVerifyRefetchesForNewKey(t *testing.T) {
	iss := appletest.NewIssuer(t)
	v := newVerifier(iss)
	now := time.Now()
	v.Now = func() time.Time { return now }

	_, err := v.Verify(t.Context(), iss.Token(appletest.Claims{Sub: "x"}))
	require.NoError(t, err)

	// Apple rotates its key: an unknown kid fetches the keys again.
	iss.KeyID = "rotated"
	now = now.Add(time.Minute)
	_, err = v.Verify(t.Context(), iss.Token(appletest.Claims{Sub: "x"}))
	require.NoError(t, err)
	assert.EqualValues(t, 2, iss.Fetches.Load())

	// Made-up kids don't make a request each.
	for range 3 {
		_, err = v.Verify(t.Context(), iss.Token(appletest.Claims{Sub: "x", Kid: "made-up"}))
		assert.ErrorIs(t, err, apple.ErrInvalid)
	}
	assert.EqualValues(t, 2, iss.Fetches.Load())
}
