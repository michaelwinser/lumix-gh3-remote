package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
)

//go:embed web/index.html
var indexHTML []byte

type server struct {
	cam    *lumix.Client
	stream *lumix.Stream

	mu        sync.Mutex
	connected bool
	model     string
	connErr   string
	streamErr string
}

func serve(ctx context.Context, cam *lumix.Client, addr string, streamPort int, open bool) error {
	s := &server{cam: cam, stream: lumix.NewStream(cam, streamPort)}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go s.connectLoop(ctx)
	go func() {
		if err := s.stream.Run(ctx); err != nil {
			log.Printf("live view unavailable: %v", err)
			s.mu.Lock()
			s.streamErr = err.Error()
			s.mu.Unlock()
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("GET /api/presets", s.presets)
	mux.HandleFunc("POST /api/action", s.action)
	mux.HandleFunc("GET /live.mjpg", s.live)

	page := "http://" + ln.Addr().String() + "/"
	log.Printf("camera %s, web remote at %s (Ctrl-C to quit)", cam.Host, page)
	if open {
		openBrowser(page)
	}
	srv := &http.Server{Handler: sameOrigin(mux), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// sameOrigin keeps other web pages from driving the camera through this
// server: state-changing requests must come from our own page.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPost && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "JSON only", http.StatusUnsupportedMediaType)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// connectLoop keeps trying the handshake until the camera accepts, and again
// whenever the connection is marked lost.
func (s *server) connectLoop(ctx context.Context) {
	for ctx.Err() == nil {
		s.mu.Lock()
		ok := s.connected
		s.mu.Unlock()
		if !ok {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			model, err := s.cam.Connect(cctx)
			cancel()
			s.mu.Lock()
			if err != nil {
				s.connErr = err.Error()
			} else {
				s.connected, s.model, s.connErr = true, model, ""
				log.Printf("connected to camera %s", model)
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *server) lost(err error) {
	var ce *lumix.Error
	refusedApp := errors.As(err, &ce) && ce.Result == "err_unsuitable_app"
	if !refusedApp && !errors.Is(err, lumix.ErrUnreachable) {
		return // the camera answered, or the error is ours; the link is fine
	}
	s.mu.Lock()
	s.connected, s.connErr = false, err.Error()
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := map[string]any{"host": s.cam.Host, "connected": s.connected, "model": s.model, "error": s.connErr, "streamError": s.streamErr}
	connected := s.connected
	s.mu.Unlock()
	if connected {
		fields, err := s.cam.State(r.Context())
		if err != nil {
			s.lost(err)
			out["connected"], out["error"] = false, err.Error()
		} else {
			state := map[string]string{}
			for _, f := range fields {
				state[f.Name] = f.Value
			}
			out["state"] = state
		}
	}
	writeJSON(w, out)
}

// settings returns every known setting with its current value and the
// values the camera offers right now.
func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	out, err := describeSettings(r.Context(), s.cam)
	if err != nil {
		s.lost(err)
		writeErr(w, err)
		return
	}
	writeJSON(w, out)
}

func (s *server) presets(w http.ResponseWriter, r *http.Request) {
	names, err := listPresets()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, names)
}

func (s *server) action(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Do     string `json:"do"`
		Dir    string `json:"dir"`
		Fast   bool   `json:"fast"`
		Type   string `json:"type"`
		Value  string `json:"value"`
		Value2 string `json:"value2"`
		Query  string `json:"query"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, c := r.Context(), s.cam
	var result any = "ok"
	var err error
	switch req.Do {
	case "capture":
		err = c.Capture(ctx)
	case "capture_cancel":
		// The page is gone by the time some releases arrive; finish anyway.
		err = c.CaptureCancel(context.WithoutCancel(ctx))
	case "af":
		err = c.AutoFocus(ctx)
	case "rec_start":
		err = c.RecordStart(ctx)
	case "rec_stop":
		err = c.RecordStop(ctx)
	case "recmode":
		err = c.RecMode(ctx)
	case "playmode":
		err = c.PlayMode(ctx)
	case "zoom":
		err = c.Zoom(context.WithoutCancel(ctx), req.Dir, req.Fast)
	case "focus":
		result, err = c.Focus(ctx, req.Dir, req.Fast)
	case "clock":
		err = c.SetClock(ctx, time.Now())
	case "set":
		err = c.SetSetting(ctx, req.Type, req.Value, req.Value2)
	case "preset_save":
		var p preset
		if _, err = presetPath(req.Name); err == nil {
			if p, err = readSettings(ctx, c, nil); err == nil {
				_, err = p.write(req.Name)
			}
		}
	case "preset_apply":
		var p preset
		if p, err = loadPreset(req.Name); err == nil {
			var refused []string
			if _, refused, err = p.apply(ctx, c); err == nil {
				result = map[string]any{"refused": refused}
			}
		}
	case "raw":
		var params []lumix.P
		for _, kv := range strings.Split(strings.TrimPrefix(strings.TrimSpace(req.Query), "cam.cgi?"), "&") {
			k, v, _ := strings.Cut(kv, "=")
			if v2, uerr := url.QueryUnescape(v); uerr == nil {
				v = v2
			}
			if k != "" {
				params = append(params, lumix.P{K: k, V: v})
			}
		}
		result, err = c.Raw(ctx, params...)
	default:
		err = fmt.Errorf("unknown action %q", req.Do)
	}
	if err != nil {
		s.lost(err)
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"result": result})
}

// live serves the live view as motion JPEG, which an <img> tag plays directly.
func (s *server) live(w http.ResponseWriter, r *http.Request) {
	const boundary = "lumixframe"
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	var seq uint64
	for {
		frame, n, err := s.stream.Next(r.Context(), seq)
		if err != nil {
			return
		}
		seq = n
		if _, err := fmt.Fprintf(w, "--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", boundary, len(frame)); err != nil {
			return
		}
		if _, err := w.Write(frame); err != nil {
			return
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return
		}
		rc.Flush()
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err == nil {
		go cmd.Wait()
	}
}
