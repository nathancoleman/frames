package display

import (
	"bufio"
	"encoding/json"
	"image"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The kiosk page, the SSE state it follows, the PNG and /touch, as a TV's WebView uses them.
func TestPreviewKiosk(t *testing.T) {
	p := NewPreview(1920, 1080)
	type touchEv struct {
		x, y int
		down bool
	}
	touches := make(chan touchEv, 4)
	p.OnPointer = func(x, y int, down bool) { touches <- touchEv{x, y, down} }
	if err := p.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	base := "http://" + p.Addr()

	res, err := http.Get(base + "/kiosk")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	for _, want := range []string{"object-fit:contain", "background:#000", "EventSource('/events')", "decode()"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("kiosk page lacks %q", want)
		}
	}
	if strings.Contains(string(page), "<button") {
		t.Error("kiosk page has chrome")
	}

	res, err = http.Get(base + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewReader(res.Body)
	readState := func() (st struct {
		Boot string
		Seq  int
		On   bool
	}) {
		t.Helper()
		for {
			l, err := lines.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(l, "data: ") {
				json.Unmarshal([]byte(strings.TrimPrefix(l, "data: ")), &st)
				return
			}
		}
	}
	first := readState()
	if first.Boot == "" || first.Seq != 0 || !first.On {
		t.Fatalf("first state %+v", first)
	}
	if err := p.Show(image.NewRGBA(image.Rect(0, 0, 1920, 1080))); err != nil {
		t.Fatal(err)
	}
	if st := readState(); st.Seq != 1 || st.Boot != first.Boot {
		t.Fatalf("after Show: %+v", st)
	}
	p.SetPower(false)
	if st := readState(); st.On {
		t.Fatal("power off not sent")
	}
	res2, err := http.Get(base + "/frame.png?k=x.1")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Header.Get("Content-Type") != "image/png" || res2.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("frame.png headers %v", res2.Header)
	}
	res2.Body.Close()

	// What the TV app posts for DPAD_RIGHT: a press and release in the right third.
	for _, down := range []bool{true, false} {
		body := `{"x":1600,"y":540,"down":` + map[bool]string{true: "true", false: "false"}[down] + `}`
		r, err := http.Post(base+"/touch", "application/json", strings.NewReader(body))
		if err != nil || r.StatusCode != 204 {
			t.Fatalf("touch: %v %v", err, r)
		}
		select {
		case ev := <-touches:
			if ev != (touchEv{1600, 540, down}) {
				t.Fatalf("touch %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("no touch")
		}
	}

	// A second preview (the agent restarted) has a different boot id, so the kiosk reloads
	// even though its seq starts over.
	if NewPreview(10, 10).boot == p.boot {
		t.Fatal("boot ids repeat")
	}
}
