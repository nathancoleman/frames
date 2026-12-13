package display

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"sync"
)

// Preview is the development display: an HTTP page that shows the current screen and turns
// mouse presses on it into touches.
type Preview struct {
	w, h int

	mu      sync.Mutex
	png     []byte
	seq     int
	on      bool
	subs    map[chan string]struct{}
	encoder png.Encoder

	// OnPointer receives presses and releases in display coordinates.
	OnPointer func(x, y int, down bool)
	// OnMove is called by the page's "Pick up the frame" button.
	OnMove func()

	srv *http.Server
}

func NewPreview(w, h int) *Preview {
	return &Preview{w: w, h: h, on: true, subs: map[chan string]struct{}{}, encoder: png.Encoder{CompressionLevel: png.BestSpeed}}
}

// Listen serves the preview on addr (localhost:8098).
func (p *Preview) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, previewPage, p.w, p.h)
	})
	mux.HandleFunc("GET /frame.png", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		b := p.png
		p.mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no streaming", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		ch := make(chan string, 8)
		p.mu.Lock()
		p.subs[ch] = struct{}{}
		first := p.stateLocked()
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			delete(p.subs, ch)
			p.mu.Unlock()
		}()
		fmt.Fprintf(w, "data: %s\n\n", first)
		fl.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-ch:
				fmt.Fprintf(w, "data: %s\n\n", msg)
				fl.Flush()
			}
		}
	})
	mux.HandleFunc("POST /touch", func(w http.ResponseWriter, r *http.Request) {
		var t struct {
			X, Y int
			Down bool
		}
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if p.OnPointer != nil {
			p.OnPointer(t.X, t.Y, t.Down)
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /move", func(w http.ResponseWriter, r *http.Request) {
		if p.OnMove != nil {
			p.OnMove()
		}
		w.WriteHeader(204)
	})
	p.srv = &http.Server{Handler: mux}
	go p.srv.Serve(ln)
	return nil
}

func (p *Preview) stateLocked() string {
	b, _ := json.Marshal(map[string]any{"seq": p.seq, "on": p.on})
	return string(b)
}

func (p *Preview) broadcastLocked() {
	msg := p.stateLocked()
	for ch := range p.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (p *Preview) Size() (int, int) { return p.w, p.h }

func (p *Preview) Show(img image.Image) error {
	if b := img.Bounds(); b.Dx() != p.w || b.Dy() != p.h {
		return fmt.Errorf("image is %dx%d, display is %dx%d", b.Dx(), b.Dy(), p.w, p.h)
	}
	var buf bytes.Buffer
	if err := p.encoder.Encode(&buf, img); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.png = buf.Bytes()
	p.seq++
	p.broadcastLocked()
	return nil
}

func (p *Preview) SetPower(on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.on = on
	p.broadcastLocked()
	return nil
}

func (p *Preview) Close() error {
	if p.srv != nil {
		return p.srv.Close()
	}
	return nil
}

const previewPage = `<!doctype html>
<html><head><meta charset="utf-8"><title>Frame preview</title>
<style>
body{margin:0;background:#e9e6e1;font:14px -apple-system,system-ui,sans-serif;color:#30343a;display:flex;flex-direction:column;align-items:center;gap:18px;padding:28px}
.bezel{padding:18px;background:#1b1c1f;border-radius:10px;box-shadow:0 24px 50px rgba(30,25,20,.35)}
.screen{position:relative;width:min(90vw,%[1]dpx);aspect-ratio:%[1]d/%[2]d;background:#000;cursor:pointer;user-select:none}
.screen img{width:100%%;height:100%%;display:block;-webkit-user-drag:none}
.off{position:absolute;inset:0;background:#000;display:none;align-items:center;justify-content:center;color:#3a3d43}
button{height:36px;padding:0 14px;border-radius:18px;border:1px solid #bdb8b0;background:#f3f1ed}
</style></head><body>
<div class="bezel"><div class="screen" id="s"><img id="img" alt="Frame screen" draggable="false"><div class="off" id="off">Backlight off: tap to wake</div></div></div>
<div>Click = tap. Hold the mouse 10 s for the Wi-Fi reset screen. <button id="move">Pick up the frame</button></div>
<script>
const W=%[1]d,H=%[2]d,s=document.getElementById('s'),img=document.getElementById('img'),off=document.getElementById('off');
function pos(e){const r=s.getBoundingClientRect();return{x:Math.round((e.clientX-r.left)/r.width*(W-1)),y:Math.round((e.clientY-r.top)/r.height*(H-1))}}
function send(e,down){const p=pos(e);fetch('/touch',{method:'POST',body:JSON.stringify({x:p.x,y:p.y,down})})}
let pressed=false;
s.addEventListener('mousedown',e=>{pressed=true;send(e,true)});
window.addEventListener('mouseup',e=>{if(pressed){pressed=false;send(e,false)}});
document.getElementById('move').onclick=()=>fetch('/move',{method:'POST'});
new EventSource('/events').onmessage=m=>{const st=JSON.parse(m.data);img.src='/frame.png?n='+st.seq;off.style.display=st.on?'none':'flex'};
</script></body></html>`
