package apns

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *ecdsa.PrivateKey) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	p8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	c, err := NewClient(p8, "KEY123", "J3GLV5WWSZ", "com.nathancoleman.frames")
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c.HTTP = srv.Client()
	c.URLs = map[string]string{"sandbox": srv.URL, "production": srv.URL + "/prod"}
	return c, key
}

func TestPush(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	var key *ecdsa.PrivateKey
	c, key := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, 2, r.ProtoMajor, "APNs needs HTTP/2")
		assert.Equal(t, "/3/device/abcd", r.URL.Path)
		assert.Equal(t, "com.nathancoleman.frames", r.Header.Get("apns-topic"))
		assert.Equal(t, "alert", r.Header.Get("apns-push-type"))
		auths = append(auths, r.Header.Get("authorization"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "f1", body["frameId"])
		assert.Equal(t, "p1", body["photoId"])
		aps := body["aps"].(map[string]any)
		assert.EqualValues(t, 1, aps["mutable-content"])
		assert.Equal(t, "Hall was touched", aps["alert"].(map[string]any)["title"])
	})

	now := time.Now()
	c.Now = func() time.Time { return now }
	n := Notification{Title: "Hall was touched", Body: "Someone tapped the screen.", FrameID: "f1", PhotoID: "p1"}
	require.NoError(t, c.Push(t.Context(), Device{Token: "abcd", Environment: "sandbox"}, n))
	require.NoError(t, c.Push(t.Context(), Device{Token: "abcd", Environment: "sandbox"}, n))
	now = now.Add(51 * time.Minute)
	require.NoError(t, c.Push(t.Context(), Device{Token: "abcd", Environment: "sandbox"}, n))

	require.Len(t, auths, 3)
	assert.Equal(t, auths[0], auths[1], "the provider token is reused")
	assert.NotEqual(t, auths[1], auths[2], "and replaced after 50 minutes")

	// The provider token is an ES256 JWT signed by the .p8 key.
	parts := strings.Split(strings.TrimPrefix(auths[0], "bearer "), ".")
	require.Len(t, parts, 3)
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	assert.JSONEq(t, `{"alg":"ES256","kid":"KEY123"}`, string(header))
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	assert.True(t, ecdsa.Verify(&key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])))
}

func TestPushBadDevice(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/device/gone":
			w.WriteHeader(http.StatusGone)
			w.Write([]byte(`{"reason":"Unregistered"}`))
		case "/3/device/bad":
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"reason":"BadDeviceToken"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"reason":"PayloadTooLarge"}`))
		}
	})

	assert.ErrorIs(t, c.Push(t.Context(), Device{Token: "gone", Environment: "sandbox"}, Notification{}), ErrBadDevice)
	assert.ErrorIs(t, c.Push(t.Context(), Device{Token: "bad", Environment: "sandbox"}, Notification{}), ErrBadDevice)
	err := c.Push(t.Context(), Device{Token: "other", Environment: "sandbox"}, Notification{})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrBadDevice)
}
