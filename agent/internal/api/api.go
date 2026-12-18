// Package api is the frame's client for section 2 of docs/api.md (frame ⇄ server).
package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nathancoleman/frames/agent/internal/update"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nathancoleman/frames/agent/certs"
	"github.com/nathancoleman/frames/agent/internal/events"
	"github.com/nathancoleman/frames/agent/internal/netx"
)

type Screen struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Hello struct {
	FrameID         string `json:"frameId"`
	Secret          string `json:"secret"`
	ClaimKeyHash    string `json:"claimKeyHash"`
	Model           string `json:"model"`
	Screen          Screen `json:"screen"`
	Version         string `json:"version"`
	HasMotionSensor bool   `json:"hasMotionSensor"`
}

type NightOff struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type Item struct {
	PhotoID         string  `json:"photoId"`
	AlbumID         string  `json:"albumId"`
	Caption         *string `json:"caption"`
	Location        *string `json:"location"`
	CaptionPosition string  `json:"captionPosition"`
	Width           int     `json:"width"` // the original photo's size; 0 from an older server
	Height          int     `json:"height"`
	Fit             string  `json:"fit"` // "cover", "whole", or "auto"/"" to choose by shape
}

type Command struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	PhotoID string `json:"photoId,omitempty"`
}

type State struct {
	Rev             int64     `json:"rev"`
	Claimed         bool      `json:"claimed"`
	Name            string    `json:"name"`
	Orientation     string    `json:"orientation"`
	IntervalSeconds int       `json:"intervalSeconds"`
	NightOff        *NightOff `json:"nightOff"`
	Awake           *bool     `json:"awake"`
	ShowCaptions    *bool     `json:"showCaptions"` // nil (older server) means true
	ShowLocation    *bool     `json:"showLocation"`
	EasyToSee       bool      `json:"easyToSee"`  // bigger captions, fewer and bigger controls
	Brightness      int       `json:"brightness"` // 10-100 percent; 0 from an older server means 100
	Playlist        []Item    `json:"playlist"`
	Commands        []Command `json:"commands"`
	GuestURL        string    `json:"guestUrl"`  // the QR code on the controls for adding a photo
	GuestCode       string    `json:"guestCode"` // the same, to type at SiteURL
	SiteURL         string    `json:"siteUrl"`
}

// Item returns the playlist entry for a photo.
func (s *State) Item(photoID string) (Item, bool) {
	if s != nil {
		for _, it := range s.Playlist {
			if it.PhotoID == photoID {
				return it, true
			}
		}
	}
	return Item{}, false
}

// CaptionFor returns the text to draw over a photo, with the showCaptions/showLocation
// toggles applied.
func (s *State) CaptionFor(photoID string) (text, location, position string) {
	if s == nil {
		return "", "", ""
	}
	for _, it := range s.Playlist {
		if it.PhotoID != photoID {
			continue
		}
		if it.Caption != nil && (s.ShowCaptions == nil || *s.ShowCaptions) {
			text = *it.Caption
		}
		if it.Location != nil && (s.ShowLocation == nil || *s.ShowLocation) {
			location = *it.Location
		}
		return text, location, it.CaptionPosition
	}
	return "", "", ""
}

// HTTPError is a non-2xx answer.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("server: %d %s", e.Status, e.Message) }

func IsStatus(err error, status int) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == status
}

type Client struct {
	Base    *url.URL
	FrameID string
	Secret  string
	HTTP    *http.Client
	// LongPoll is the state request's timeout; the server holds it up to 45 s.
	LongPoll time.Duration
}

// IsLocalDev reports whether base is plain http to this machine, the only case where TLS is
// skipped.
func IsLocalDev(u *url.URL) bool {
	h := u.Hostname()
	return u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

// New makes a client that trusts only the embedded ISRG roots (or caFile instead).
func New(server, frameID, secret, caFile string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(server, "/"))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !IsLocalDev(u) {
		return nil, fmt.Errorf("server must be https (plain http only for localhost): %s", server)
	}
	var pool *x509.CertPool
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s has no certificates", caFile)
		}
	} else if pool, err = certs.Pool(); err != nil {
		return nil, err
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return netx.Dial(ctx, network, addr)
		},
		TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 20 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 4,
		ForceAttemptHTTP2:   true,
	}
	return &Client{Base: u, FrameID: frameID, Secret: secret, HTTP: &http.Client{Transport: tr}, LongPoll: 60 * time.Second}, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, auth bool, timeout time.Duration) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(ctx, method, c.Base.String()+path, rd)
	if err != nil {
		cancel()
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Frame "+c.FrameID+"."+c.Secret)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelBody{resp.Body, cancel}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e.Error = strings.TrimSpace(string(b))
		}
		return nil, &HTTPError{Status: resp.StatusCode, Message: e.Error}
	}
	return resp, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func decode(resp *http.Response, v any) error {
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v)
}

// Hello registers or re-registers the frame and returns whether it is claimed.
func (c *Client) Hello(ctx context.Context, h Hello) (bool, error) {
	resp, err := c.do(ctx, "POST", "/frame/v1/hello", h, false, 30*time.Second)
	if err != nil {
		return false, err
	}
	var out struct {
		Claimed bool `json:"claimed"`
	}
	return out.Claimed, decode(resp, &out)
}

// State long-polls for a state newer than rev.
func (c *Client) State(ctx context.Context, rev int64) (State, error) {
	var st State
	resp, err := c.do(ctx, "GET", fmt.Sprintf("/frame/v1/state?rev=%d", rev), nil, true, c.LongPoll)
	if err != nil {
		return st, err
	}
	return st, decode(resp, &st)
}

// SetInterval changes the frame's interval from its own controls.
func (c *Client) SetInterval(ctx context.Context, seconds int) error {
	return c.send(ctx, "PATCH", "/frame/v1/settings", map[string]int{"intervalSeconds": seconds})
}

// SetBrightness changes the frame's brightness (10-100 percent) from its own controls.
func (c *Client) SetBrightness(ctx context.Context, pct int) error {
	return c.send(ctx, "PATCH", "/frame/v1/settings", map[string]int{"brightness": pct})
}

// HidePhoto stops this frame showing a photo.
func (c *Client) HidePhoto(ctx context.Context, photoID string) error {
	return c.send(ctx, "POST", "/frame/v1/photos/"+url.PathEscape(photoID)+"/hide", nil)
}

// SetPhotoFit changes how a photo is shown: "cover" or "whole".
func (c *Client) SetPhotoFit(ctx context.Context, photoID, fit string) error {
	return c.send(ctx, "PATCH", "/frame/v1/photos/"+url.PathEscape(photoID), map[string]string{"fit": fit})
}

func (c *Client) send(ctx context.Context, method, path string, body any) error {
	resp, err := c.do(ctx, method, path, body, true, 20*time.Second)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// CheckUpdate asks for a build newer than build; nil when there isn't one.
func (c *Client) CheckUpdate(ctx context.Context, build int) (*update.Release, error) {
	resp, err := c.do(ctx, "GET", "/frame/v1/update?build="+strconv.Itoa(build), nil, true, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	var r update.Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

// FetchUpdate downloads the latest build's binary (at most 64 MB).
func (c *Client) FetchUpdate(ctx context.Context) ([]byte, error) {
	resp, err := c.do(ctx, "GET", "/frame/v1/update/agent", nil, true, 10*time.Minute)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

func (c *Client) Done(ctx context.Context, commandID string) error {
	resp, err := c.do(ctx, "POST", "/frame/v1/commands/"+url.PathEscape(commandID)+"/done", nil, true, 20*time.Second)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Photo fetches a photo sized for a w×h screen: fit "fill" crops it to exactly w×h, "contain"
// scales the whole photo to fit inside.
func (c *Client) Photo(ctx context.Context, photoID string, w, h int, fit string) ([]byte, error) {
	resp, err := c.do(ctx, "GET", fmt.Sprintf("/frame/v1/photos/%s?w=%d&h=%d&fit=%s", url.PathEscape(photoID), w, h, url.QueryEscape(fit)), nil, true, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

func (c *Client) Events(ctx context.Context, evs []events.Event) error {
	resp, err := c.do(ctx, "POST", "/frame/v1/events", map[string]any{"events": evs}, true, 30*time.Second)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
