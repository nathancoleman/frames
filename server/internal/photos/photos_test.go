package photos

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testJPEG(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

func size(t *testing.T, path string) (int, int) {
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	cfg, err := jpeg.DecodeConfig(f)
	require.NoError(t, err)
	return cfg.Width, cfg.Height
}

func TestInspect(t *testing.T) {
	w, h, err := Inspect(testJPEG(t, 300, 200))
	require.NoError(t, err)
	assert.Equal(t, []int{300, 200}, []int{w, h})

	_, _, err = Inspect([]byte("\x89PNG\r\n"))
	assert.ErrorIs(t, err, ErrNotJPEG)
	// A JPEG header with nothing after it doesn't decode.
	_, _, err = Inspect(testJPEG(t, 300, 200)[:200])
	assert.ErrorIs(t, err, ErrNotJPEG)
}

func TestSizes(t *testing.T) {
	s, err := New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, s.Save("p1", testJPEG(t, 3000, 2000)))
	require.NoError(t, s.Save("small", testJPEG(t, 300, 200)))

	for _, tc := range []struct {
		name  string
		w, h  int
		fit   string
		wantW int
		wantH int
	}{
		{"fill landscape", 1280, 800, Fill, 1280, 800},
		{"fill portrait from landscape", 800, 1280, Fill, 800, 1280},
		{"fill square", 16, 16, Fill, 16, 16},
		{"fill max", 2048, 2048, Fill, 2048, 2048},
		{"contain wide box", 1280, 400, Contain, 600, 400},
		{"contain tall box", 600, 1280, Contain, 600, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := s.Fitted("p1", tc.w, tc.h, tc.fit)
			require.NoError(t, err)
			w, h := size(t, path)
			assert.Equal(t, []int{tc.wantW, tc.wantH}, []int{w, h})
		})
	}

	// Small photos are scaled up to fill.
	path, err := s.Fitted("small", 1024, 600, Fill)
	require.NoError(t, err)
	w, h := size(t, path)
	assert.Equal(t, []int{1024, 600}, []int{w, h})

	for _, bad := range [][2]int{{15, 100}, {100, 2049}, {0, 0}} {
		_, err := s.Fitted("p1", bad[0], bad[1], Fill)
		assert.Error(t, err)
	}
	_, err = s.Fitted("missing", 100, 100, Fill)
	assert.ErrorIs(t, err, os.ErrNotExist)

	thumb, err := s.Sized("p1", ThumbEdge)
	require.NoError(t, err)
	w, h = size(t, thumb)
	assert.Equal(t, []int{400, 267}, []int{w, h})

	large, err := s.Sized("p1", LargeEdge)
	require.NoError(t, err)
	w, h = size(t, large)
	assert.Equal(t, []int{2048, 1365}, []int{w, h})

	// A photo already small enough is served as uploaded.
	orig, err := s.Sized("small", ThumbEdge)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(s.dir, "small.jpg"), orig)
}

func TestRenditionCap(t *testing.T) {
	s, err := New(t.TempDir())
	require.NoError(t, err)
	s.MaxRenditions = 3
	require.NoError(t, s.Save("p1", testJPEG(t, 400, 300)))
	_, err = s.Sized("p1", 100)
	require.NoError(t, err)

	for i := range 6 {
		_, err := s.Fitted("p1", 100+i, 100, Fill)
		require.NoError(t, err)
	}

	entries, err := os.ReadDir(s.cacheDir("p1"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// The newest three w×h copies stay, and edge copies don't count.
	assert.ElementsMatch(t, []string{"edge-100.jpg", "103x100-fill.jpg", "104x100-fill.jpg", "105x100-fill.jpg"}, names)

	require.NoError(t, s.Remove("p1"))
	_, err = os.Stat(s.cacheDir("p1"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}
