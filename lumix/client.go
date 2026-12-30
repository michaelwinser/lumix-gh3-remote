// Package lumix speaks the HTTP/UDP protocol that Panasonic Lumix cameras
// expose over WiFi (the one used by the "Lumix Link" / "Image App" phone apps).
//
// Everything goes through GET http://CAMERA/cam.cgi?mode=...; live view is a
// stream of UDP datagrams, one JPEG per datagram.
package lumix

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultHost is the camera's address when the computer joins the camera's
// own access point. (On the GH3 it is usually 192.168.54.1.)
const DefaultHost = "192.168.54.1"

// appID identifies this program to the camera's access control. Newer bodies
// (GX80, G9, GH5...) expect a UUID here; the GH3 era accepted "0".
const appID = "6C756D69-7863-746C-0001-476F4C616E67"

// Client talks to one camera.
type Client struct {
	Host string // IP or host[:port] of the camera
	Name string // device name shown on the camera when it asks to accept the connection
	HTTP *http.Client
	// Log, if set, receives one line per request.
	Log func(format string, args ...any)

	connecting atomic.Bool
	menuMu     sync.Mutex
	menuDef    *MenuDef
}

// New returns a client for the camera at host.
func New(host string) *Client {
	return &Client{
		Host: host,
		Name: "lumixctl",
		HTTP: &http.Client{Timeout: 8 * time.Second},
	}
}

// Error is a non-ok result reported by the camera, e.g. "err_busy",
// "err_param", "err_unsuitable_app", "err_reject".
type Error struct {
	Result string
	Query  string
}

func (e *Error) Error() string {
	msg := "camera answered " + strconv.Quote(e.Result) + " to " + e.Query
	switch e.Result {
	case "err_unsuitable_app":
		msg += " (the camera has not accepted this program; run `connect` and confirm on the camera)"
	case "err_reject":
		msg += " (not allowed in the camera's current mode or state)"
	case "err_busy":
		msg += " (camera busy; retry)"
	}
	return msg
}

// ErrUnreachable wraps network failures talking to the camera.
var ErrUnreachable = errors.New("camera unreachable")

// P is one query parameter. Order matters to some firmware, so requests are
// built from an ordered list rather than a map.
type P struct{ K, V string }

func encode(params []P) string {
	var b strings.Builder
	for i, p := range params {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.K)
		b.WriteByte('=')
		// The camera wants %20, not "+", for spaces.
		b.WriteString(strings.ReplaceAll(url.QueryEscape(p.V), "+", "%20"))
	}
	return b.String()
}

// Raw sends cam.cgi?<params> and returns the body without interpreting it.
func (c *Client) Raw(ctx context.Context, params ...P) (string, error) {
	q := encode(params)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.Host+"/cam.cgi?"+q, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w at %s: %w", ErrUnreachable, c.Host, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(string(data))
	if c.Log != nil {
		c.Log("%s -> %s", q, abbreviate(body))
	}
	if resp.StatusCode != http.StatusOK {
		return body, fmt.Errorf("camera returned HTTP %s for %s", resp.Status, q)
	}
	return body, nil
}

// Do sends a request and fails unless the camera's result is "ok". The camera
// answers 200 even on errors, so the result has to be dug out of the body.
func (c *Client) Do(ctx context.Context, params ...P) (string, error) {
	body, err := c.Raw(ctx, params...)
	if err != nil {
		return body, err
	}
	r := Result(body)
	if r == "err_unsuitable_app" && !c.connecting.Load() {
		// The camera forgets us between WiFi sessions: register, then retry.
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, cerr := c.Connect(cctx)
		cancel()
		if cerr == nil {
			if body, err = c.Raw(ctx, params...); err != nil {
				return body, err
			}
			r = Result(body)
		}
	}
	if r != "ok" {
		return body, &Error{Result: r, Query: encode(params)}
	}
	return body, nil
}

// Result extracts the result code from a reply. Replies come either as XML
// (<camrply><result>ok</result>...) or as CSV ("ok,GH3", "ok,512,1023").
func Result(body string) string {
	if i := strings.Index(body, "<result>"); i >= 0 {
		rest := body[i+len("<result>"):]
		if j := strings.Index(rest, "</result>"); j >= 0 {
			return strings.TrimSpace(rest[:j])
		}
	}
	if strings.HasPrefix(body, "<") {
		return "unrecognised reply"
	}
	first, _, _ := strings.Cut(body, ",")
	if first = strings.TrimSpace(first); first != "" && len(first) < 64 {
		return first
	}
	return "empty reply"
}

func abbreviate(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

// Connect performs the access-control handshake and puts the camera into
// recording mode. On first contact the camera shows a prompt on its screen
// that has to be accepted; Connect keeps asking until that happens or ctx
// expires. It returns the camera's model name when the camera reports one.
func (c *Client) Connect(ctx context.Context) (model string, err error) {
	c.connecting.Store(true)
	defer c.connecting.Store(false)
	ids := []string{appID, "0"}
	var last string
	for attempt := 0; ; attempt++ {
		for _, id := range ids {
			body, err := c.Raw(ctx, P{"mode", "accctrl"}, P{"type", "req_acc"}, P{"value", id}, P{"value2", c.Name})
			if err != nil {
				return "", err
			}
			last = Result(body)
			if last == "ok" {
				_, model, _ = strings.Cut(body, ",")
				model, _, _ = strings.Cut(model, ",")
				// Best effort; older firmware does not know this setting.
				c.Raw(ctx, P{"mode", "setsetting"}, P{"type", "device_name"}, P{"value", c.Name})
				return strings.TrimSpace(model), c.RecMode(ctx)
			}
			if strings.HasPrefix(last, "ok_under_research") {
				break // prompt is on the camera screen; ask again with the same id
			}
			if last == "err_non_support" {
				// No access control in this connection mode (seen on a GH3
				// joined to a home network): commands work straight away.
				return "", c.RecMode(ctx)
			}
		}
		if !strings.HasPrefix(last, "ok_under_research") && attempt >= 2 {
			// Very old firmware has no access control at all; if plain
			// commands work, carry on without it.
			if err := c.RecMode(ctx); err == nil {
				return "", nil
			}
			return "", &Error{Result: last, Query: "mode=accctrl&type=req_acc"}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("camera did not grant access (last answer %q): %w", last, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) camcmd(ctx context.Context, v string) error {
	_, err := c.Do(ctx, P{"mode", "camcmd"}, P{"value", v})
	return err
}

// RecMode switches the camera to recording (shooting) mode.
func (c *Client) RecMode(ctx context.Context) error { return c.camcmd(ctx, "recmode") }

// PlayMode switches the camera to playback mode.
func (c *Client) PlayMode(ctx context.Context) error { return c.camcmd(ctx, "playmode") }

// Capture presses the shutter. With a continuous drive mode, or in bulb, the
// camera keeps shooting until CaptureCancel.
func (c *Client) Capture(ctx context.Context) error { return c.camcmd(ctx, "capture") }

// CaptureCancel releases the shutter.
func (c *Client) CaptureCancel(ctx context.Context) error { return c.camcmd(ctx, "capture_cancel") }

// Shoot takes pictures for the given hold time: zero for a single frame,
// longer for a burst or a bulb exposure.
func (c *Client) Shoot(ctx context.Context, hold time.Duration) error {
	if err := c.Capture(ctx); err != nil {
		return err
	}
	select {
	case <-time.After(hold):
	case <-ctx.Done():
	}
	// Always release, even if ctx was cancelled mid-exposure.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return c.CaptureCancel(rctx)
}

// AutoFocus triggers a one-shot autofocus.
func (c *Client) AutoFocus(ctx context.Context) error { return c.camcmd(ctx, "oneshot_af") }

// RecordStart starts video recording.
func (c *Client) RecordStart(ctx context.Context) error { return c.camcmd(ctx, "video_recstart") }

// ErrNoRecordStop reports a camera that cannot stop a recording on request.
// A GH3 (firmware 2.11) rejects video_recstop: a remotely started clip always
// runs for the "videorectime" setting (seconds) and then ends by itself.
var ErrNoRecordStop = errors.New("this camera cannot stop a recording remotely; the clip ends by itself after the video clip length (videorectime)")

// RecordStop stops video recording.
func (c *Client) RecordStop(ctx context.Context) error {
	err := c.camcmd(ctx, "video_recstop")
	var ce *Error
	if errors.As(err, &ce) && ce.Result == "err_param" {
		return ErrNoRecordStop
	}
	return err
}

// RecordFor starts a recording of a fixed length on cameras that work that
// way (see ErrNoRecordStop). The camera wants whole seconds, at least 2.
func (c *Client) RecordFor(ctx context.Context, d time.Duration) error {
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 2 {
		return errors.New("clip length must be at least 2 seconds")
	}
	if err := c.SetSetting(ctx, "videorectime", strconv.Itoa(secs), ""); err != nil {
		return err
	}
	return c.RecordStart(ctx)
}

// Zoom drives a power-zoom lens. dir is "tele", "wide" or "stop"; the lens
// keeps moving until "stop".
func (c *Client) Zoom(ctx context.Context, dir string, fast bool) error {
	if dir == "stop" {
		return c.camcmd(ctx, "zoomstop")
	}
	v, err := motion(dir, fast)
	if err != nil {
		return err
	}
	return c.camcmd(ctx, v)
}

// Focus nudges manual focus one step. dir is "tele" (towards infinity) or
// "wide" (towards near). It returns the camera's reply fields after "ok",
// normally the current and maximum focus position.
func (c *Client) Focus(ctx context.Context, dir string, fast bool) ([]string, error) {
	v, err := motion(dir, fast)
	if err != nil {
		return nil, err
	}
	body, err := c.Do(ctx, P{"mode", "camctrl"}, P{"type", "focus"}, P{"value", v})
	if err != nil {
		return nil, err
	}
	return strings.Split(body, ",")[1:], nil
}

func motion(dir string, fast bool) (string, error) {
	if dir != "tele" && dir != "wide" {
		return "", fmt.Errorf("direction must be tele or wide, not %q", dir)
	}
	if fast {
		return dir + "-fast", nil
	}
	return dir + "-normal", nil
}

// GetSetting reads one setting, e.g. "iso", "shtrspeed", "focal", "focusmode".
// It returns the raw camera value (see Setting.Decode for a readable form).
// Some settings carry a second part, returned as value2: the bracket step of
// drivemode=autobracket, the adjustments of a photo style.
func (c *Client) GetSetting(ctx context.Context, typ string) (value, value2 string, err error) {
	body, err := c.Do(ctx, P{"mode", "getsetting"}, P{"type", typ})
	if err != nil {
		return "", "", err
	}
	var r struct {
		Setting *struct {
			Attrs []xml.Attr `xml:",any,attr"`
			Text  string     `xml:",chardata"`
		} `xml:"settingvalue"`
	}
	if err := xml.Unmarshal([]byte(body), &r); err != nil {
		return "", "", fmt.Errorf("cannot parse reply %q: %w", abbreviate(body), err)
	}
	if r.Setting == nil || len(r.Setting.Attrs) == 0 {
		return "", "", errors.New("camera reply carried no value: " + abbreviate(body))
	}
	value2 = strings.TrimSpace(r.Setting.Text)
	for _, a := range r.Setting.Attrs {
		if a.Name.Local == typ {
			return a.Value, value2, nil
		}
	}
	return r.Setting.Attrs[0].Value, value2, nil
}

// SetSetting writes one setting using the camera's raw value. value2 is
// only used by a few settings (e.g. whitebalance=color_temp, value2=5500).
func (c *Client) SetSetting(ctx context.Context, typ, value, value2 string) error {
	params := []P{{"mode", "setsetting"}, {"type", typ}, {"value", value}}
	if value2 != "" {
		params = append(params, P{"value2", value2})
	}
	_, err := c.Do(ctx, params...)
	return err
}

// SetClock sets the camera clock, keeping t's time zone.
func (c *Client) SetClock(ctx context.Context, t time.Time) error {
	return c.SetSetting(ctx, "clock", t.UTC().Format("20060102150405")+t.Format("-0700"), "")
}

// Info fetches one of the getinfo documents: "capability", "allmenu",
// "curmenu" (XML) or "lens" (CSV).
func (c *Client) Info(ctx context.Context, typ string) (string, error) {
	return c.Do(ctx, P{"mode", "getinfo"}, P{"type", typ})
}

// Field is one entry of the camera state.
type Field struct{ Name, Value string }

// State polls the camera state (battery, mode, remaining shots, recording...).
// Calling it at least every ten seconds also keeps the live view alive.
func (c *Client) State(ctx context.Context) ([]Field, error) {
	body, err := c.Do(ctx, P{"mode", "getstate"})
	if err != nil {
		return nil, err
	}
	var r struct {
		State struct {
			Items []struct {
				XMLName xml.Name
				Text    string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"state"`
	}
	if err := xml.Unmarshal([]byte(body), &r); err != nil {
		return nil, fmt.Errorf("cannot parse state %q: %w", abbreviate(body), err)
	}
	fields := make([]Field, 0, len(r.State.Items))
	for _, it := range r.State.Items {
		fields = append(fields, Field{it.XMLName.Local, strings.TrimSpace(it.Text)})
	}
	return fields, nil
}
