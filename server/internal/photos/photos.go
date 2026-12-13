// Package photos keeps uploaded JPEGs on disk and makes resized copies of
// them on demand, cached next to the originals.
package photos

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

const (
	MaxUpload = 20 << 20
	ThumbEdge = 400
	LargeEdge = 2048
	MinSide   = 16
	MaxSide   = 2048
	// Quality is the JPEG quality of every resized copy.
	Quality = 85
	// DefaultMaxRenditions caps the w×h copies kept for one photo. Frames ask
	// for their own screen size, so a household needs only a few.
	DefaultMaxRenditions = 8
)

var ErrNotJPEG = errors.New("not a JPEG that can be read")

// Store holds the files under dir: dir/<id>.jpg for originals and
// dir/cache/<id>/ for resized copies.
type Store struct {
	dir           string
	MaxRenditions int
	// renders limits how many images are decoded at once, to bound memory.
	renders chan struct{}
}

func New(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, MaxRenditions: DefaultMaxRenditions, renders: make(chan struct{}, 2)}, nil
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *Store) original(id string) string { return filepath.Join(s.dir, id+".jpg") }
func (s *Store) cacheDir(id string) string { return filepath.Join(s.dir, "cache", id) }

// Inspect checks that data is a JPEG that decodes, and returns its size.
func Inspect(data []byte) (width, height int, err error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, ErrNotJPEG
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 {
		return 0, 0, ErrNotJPEG
	}
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
		return 0, 0, ErrNotJPEG
	}
	return cfg.Width, cfg.Height, nil
}

// Save writes an original as it was uploaded.
func (s *Store) Save(id string, data []byte) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("bad photo id %q", id)
	}
	return writeFile(s.original(id), data)
}

// Remove deletes a photo's original and copies.
func (s *Store) Remove(id string) error {
	if !idPattern.MatchString(id) {
		return nil
	}
	err := os.Remove(s.original(id))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return errors.Join(err, os.RemoveAll(s.cacheDir(id)))
}

// Sized returns the path of a copy whose long edge is at most edge pixels.
// Photos already that small are served as uploaded.
func (s *Store) Sized(id string, edge int) (string, error) {
	if !idPattern.MatchString(id) {
		return "", os.ErrNotExist
	}
	orig := s.original(id)
	f, err := os.Open(orig)
	if err != nil {
		return "", err
	}
	cfg, err := jpeg.DecodeConfig(f)
	f.Close()
	if err != nil {
		return "", err
	}
	if max(cfg.Width, cfg.Height) <= edge {
		return orig, nil
	}

	path := filepath.Join(s.cacheDir(id), fmt.Sprintf("edge-%d.jpg", edge))
	return path, s.cached(path, func() (image.Image, error) {
		src, err := s.decode(id)
		if err != nil {
			return nil, err
		}
		w, h := fitWithin(src.Bounds().Dx(), src.Bounds().Dy(), edge, edge)
		return scale(src, src.Bounds(), w, h), nil
	})
}

// Fit modes for Fitted.
const (
	Fill    = "fill"
	Contain = "contain"
)

// Fitted returns the path of a copy that fills exactly w×h (cropping the
// middle), or for Contain, that fits within w×h.
func (s *Store) Fitted(id string, w, h int, fit string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", os.ErrNotExist
	}
	if w < MinSide || h < MinSide || w > MaxSide || h > MaxSide || (fit != Fill && fit != Contain) {
		return "", fmt.Errorf("bad size %dx%d %s", w, h, fit)
	}
	if _, err := os.Stat(s.original(id)); err != nil {
		return "", err
	}

	path := filepath.Join(s.cacheDir(id), fmt.Sprintf("%dx%d-%s.jpg", w, h, fit))
	err := s.cached(path, func() (image.Image, error) {
		src, err := s.decode(id)
		if err != nil {
			return nil, err
		}
		b := src.Bounds()
		if fit == Contain {
			cw, ch := fitWithin(b.Dx(), b.Dy(), w, h)
			return scale(src, b, cw, ch), nil
		}
		return scale(src, coverCrop(b, w, h), w, h), nil
	})
	if err != nil {
		return "", err
	}

	s.trim(id, path)
	return path, nil
}

// cached makes the file at path with render unless it's already there. A hit
// refreshes its time, so trim drops the least recently used copies.
func (s *Store) cached(path string, render func() (image.Image, error)) error {
	if _, err := os.Stat(path); err == nil {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
		return nil
	}

	s.renders <- struct{}{}
	defer func() { <-s.renders }()

	// Another request may have made it while this one waited.
	if _, err := os.Stat(path); err == nil {
		return nil
	}

	img, err := render()
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: Quality}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFile(path, buf.Bytes())
}

// trim keeps at most MaxRenditions w×h copies of a photo, never removing keep.
func (s *Store) trim(id, keep string) {
	entries, err := os.ReadDir(s.cacheDir(id))
	if err != nil {
		return
	}

	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "edge-") || !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, file{filepath.Join(s.cacheDir(id), e.Name()), info.ModTime()})
	}
	if len(files) <= s.MaxRenditions {
		return
	}

	slices.SortFunc(files, func(a, b file) int { return a.mod.Compare(b.mod) })
	for _, f := range files[:len(files)-s.MaxRenditions] {
		if f.path != keep {
			_ = os.Remove(f.path)
		}
	}
}

func (s *Store) decode(id string) (image.Image, error) {
	f, err := os.Open(s.original(id))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jpeg.Decode(f)
}

// fitWithin scales w×h to the largest size that fits in maxW×maxH.
func fitWithin(w, h, maxW, maxH int) (int, int) {
	r := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	return max(1, int(math.Round(float64(w)*r))), max(1, int(math.Round(float64(h)*r)))
}

// coverCrop is the middle part of b with the aspect ratio of w×h.
func coverCrop(b image.Rectangle, w, h int) image.Rectangle {
	sw, sh := float64(b.Dx()), float64(b.Dy())
	r := math.Max(float64(w)/sw, float64(h)/sh)
	cw := min(b.Dx(), max(1, int(math.Round(float64(w)/r))))
	ch := min(b.Dy(), max(1, int(math.Round(float64(h)/r))))
	x := b.Min.X + (b.Dx()-cw)/2
	y := b.Min.Y + (b.Dy()-ch)/2
	return image.Rect(x, y, x+cw, y+ch)
}

func scale(src image.Image, from image.Rectangle, w, h int) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, from, draw.Src, nil)
	return dst
}

// writeFile writes through a temporary file, so readers never see half a file.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
