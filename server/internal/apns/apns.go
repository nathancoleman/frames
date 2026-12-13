// Package apns sends push notifications through Apple Push Notification
// service with a token (.p8) key.
package apns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	ProductionURL = "https://api.push.apple.com"
	SandboxURL    = "https://api.sandbox.push.apple.com"
	// tokenLifetime is under Apple's one hour, and over its 20-minute
	// minimum between new tokens.
	tokenLifetime = 50 * time.Minute
)

// ErrBadDevice means the device token should be forgotten.
var ErrBadDevice = errors.New("device token is no longer valid")

type Device struct {
	Token       string
	Environment string // "sandbox" or "production"
}

type Notification struct {
	Title   string
	Body    string
	FrameID string
	PhotoID string
}

// Pusher sends one notification to one device.
type Pusher interface {
	Push(ctx context.Context, d Device, n Notification) error
}

// Payload is the JSON body APNs gets. mutable-content lets the app's
// notification service extension attach the photo.
func Payload(n Notification) ([]byte, error) {
	type alert struct {
		Title string `json:"title"`
		Body  string `json:"body,omitempty"`
	}
	type aps struct {
		Alert          alert  `json:"alert"`
		Sound          string `json:"sound"`
		MutableContent int    `json:"mutable-content"`
		ThreadID       string `json:"thread-id,omitempty"`
	}
	return json.Marshal(struct {
		APS     aps    `json:"aps"`
		FrameID string `json:"frameId,omitempty"`
		PhotoID string `json:"photoId,omitempty"`
	}{aps{alert{n.Title, n.Body}, "default", 1, n.FrameID}, n.FrameID, n.PhotoID})
}

// Client talks HTTP/2 to APNs.
type Client struct {
	keyID, teamID, topic string
	key                  *ecdsa.PrivateKey
	HTTP                 *http.Client
	// URLs maps a device's environment to the APNs host. Tests replace it.
	URLs map[string]string
	Now  func() time.Time

	mu       sync.Mutex
	token    string
	issuedAt time.Time
}

// NewClient reads the .p8 key's PEM contents.
func NewClient(p8, keyID, teamID, topic string) (*Client, error) {
	block, _ := pem.Decode([]byte(p8))
	if block == nil {
		return nil, errors.New("APNS_KEY_P8 isn't a PEM key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("read APNS_KEY_P8: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("APNS_KEY_P8 isn't an EC key")
	}
	if keyID == "" || teamID == "" || topic == "" {
		return nil, errors.New("APNs needs a key id, team id and topic")
	}

	return &Client{
		keyID: keyID, teamID: teamID, topic: topic, key: key,
		HTTP: &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 5 * time.Minute},
		},
		URLs: map[string]string{"production": ProductionURL, "sandbox": SandboxURL},
		Now:  time.Now,
	}, nil
}

// providerToken returns the ES256 JWT, making a new one every 50 minutes.
func (c *Client) providerToken(fresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.Now()
	if !fresh && c.token != "" && now.Sub(c.issuedAt) < tokenLifetime {
		return c.token, nil
	}

	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signing := enc(map[string]string{"alg": "ES256", "kid": c.keyID}) + "." +
		enc(map[string]any{"iss": c.teamID, "iat": now.Unix()})
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])

	c.token = signing + "." + base64.RawURLEncoding.EncodeToString(sig)
	c.issuedAt = now
	return c.token, nil
}

func (c *Client) Push(ctx context.Context, d Device, n Notification) error {
	base, ok := c.URLs[d.Environment]
	if !ok {
		return fmt.Errorf("unknown APNs environment %q", d.Environment)
	}
	body, err := Payload(n)
	if err != nil {
		return err
	}

	for attempt := range 2 {
		token, err := c.providerToken(attempt > 0)
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/3/device/"+d.Token, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("authorization", "bearer "+token)
		req.Header.Set("apns-topic", c.topic)
		req.Header.Set("apns-push-type", "alert")
		req.Header.Set("apns-priority", "10")
		req.Header.Set("content-type", "application/json")

		resp, err := c.HTTP.Do(req)
		if err != nil {
			return err
		}
		var out struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out)
		resp.Body.Close()

		switch {
		case resp.StatusCode == http.StatusOK:
			return nil
		case resp.StatusCode == http.StatusGone,
			resp.StatusCode == http.StatusBadRequest && out.Reason == "BadDeviceToken":
			return fmt.Errorf("%w: %d %s", ErrBadDevice, resp.StatusCode, out.Reason)
		case resp.StatusCode == http.StatusForbidden && out.Reason == "ExpiredProviderToken" && attempt == 0:
			continue
		default:
			return fmt.Errorf("APNs answered %d %s", resp.StatusCode, out.Reason)
		}
	}

	return errors.New("APNs kept rejecting the provider token")
}

// LogPusher is used when APNs isn't configured: it only logs.
type LogPusher struct{}

func (LogPusher) Push(_ context.Context, d Device, n Notification) error {
	log.Printf("push (APNs not configured) to %s device …%s: %q %q frame=%s photo=%s",
		d.Environment, tail(d.Token), n.Title, n.Body, n.FrameID, n.PhotoID)
	return nil
}

// tail shows only the end of a device token in logs.
func tail(token string) string {
	if len(token) <= 6 {
		return strings.Repeat("*", len(token))
	}
	return token[len(token)-6:]
}
