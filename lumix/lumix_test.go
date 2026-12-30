package lumix_test

import (
	"bytes"
	"context"
	"image/jpeg"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
	"github.com/michaelwinser/lumix-gh3-remote/lumix/fakecam"
)

// Values the original Control.html (tested on a GH3) sends.
func TestShutterEncoding(t *testing.T) {
	for in, want := range map[string]string{
		"1/4000": "3072/256", "1/250": "2048/256", "1/200": "1963/256", "1/60": "1536/256", "1/50": "1451/256",
		"1/1.3": "86/256", "1s": "0/256", "1.3s": "-85/256", "2s": "-256/256", "4s": "-512/256", `30"`: "-1280/256",
		"60s": "-1536/256", "1/8000": "3328/256", "2048/256": "2048/256",
	} {
		got, err := lumix.EncodeShutter(in)
		if err != nil || got != want {
			t.Errorf("EncodeShutter(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for raw, want := range map[string]string{
		"2048/256": "1/250", "0/256": "1s", "-256/256": "2s", "86/256": "1/1.3", "-1365/256": "40s", "16384/256": "16384/256",
	} {
		if got := lumix.DecodeShutter(raw); got != want {
			t.Errorf("DecodeShutter(%q) = %q; want %q", raw, got, want)
		}
	}
	if _, err := lumix.EncodeShutter("250"); err == nil {
		t.Error("bare number should be rejected as ambiguous")
	}
}

func TestApertureEncoding(t *testing.T) {
	for in, want := range map[string]string{
		"1.8": "427/256", "f/2": "512/256", "2.8": "768/256", "f5.6": "1280/256", "6.3": "1366/256",
		"8": "1536/256", "16": "2048/256", "22": "2304/256", "1.7": "392/256",
	} {
		got, err := lumix.EncodeAperture(in)
		if err != nil || got != want {
			t.Errorf("EncodeAperture(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for raw, want := range map[string]string{"1280/256": "f/5.6", "392/256": "f/1.7", "938/256": "f/3.5", "1364/256": "f/6.3"} {
		if got := lumix.DecodeAperture(raw); got != want {
			t.Errorf("DecodeAperture(%q) = %q; want %q", raw, got, want)
		}
	}
}

func TestExposureEncoding(t *testing.T) {
	for in, want := range map[string]string{"0": "0", "-1/3": "-1/3", "+1": "1", "1.7": "5/3", "-0.3": "-1/3", "8/3": "8/3", "3/3": "1"} {
		got, err := lumix.EncodeExposure(in)
		if err != nil || got != want {
			t.Errorf("EncodeExposure(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if got := lumix.DecodeExposure("-5/3"); got != "-1.7 EV" {
		t.Errorf("DecodeExposure = %q", got)
	}
}

func TestResult(t *testing.T) {
	for body, want := range map[string]string{
		`<?xml version="1.0" encoding="UTF-8"?><camrply><result>ok</result></camrply>`: "ok",
		`<camrply><result>err_busy</result></camrply>`:                                 "err_busy",
		"ok,DMC-GH3":       "ok",
		"ok,512,1023":      "ok",
		"err_reject":       "err_reject",
		"":                 "empty reply",
		"<html>404</html>": "unrecognised reply",
	} {
		if got := lumix.Result(body); got != want {
			t.Errorf("Result(%q) = %q; want %q", body, got, want)
		}
	}
}

func connect(t *testing.T) (*fakecam.Camera, *lumix.Client) {
	t.Helper()
	cam := fakecam.Start()
	t.Cleanup(cam.Close)
	c := lumix.New(cam.Host)
	c.Name = "Lumix Test"
	if _, err := c.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return cam, c
}

func TestConnectWaitsForPrompt(t *testing.T) {
	cam := fakecam.Start()
	defer cam.Close()
	cam.PromptsBeforeAccept = 2
	c := lumix.New(cam.Host)
	c.Name = "Lumix Test"

	if body, err := c.Raw(context.Background(), lumix.P{K: "mode", V: "getstate"}); err != nil || lumix.Result(body) != "err_unsuitable_app" {
		t.Fatalf("before connecting: %q, %v; want err_unsuitable_app", body, err)
	}
	model, err := c.Connect(context.Background())
	if err != nil || model != "DMC-GH3" {
		t.Fatalf("Connect = %q, %v", model, err)
	}
	reqs := cam.Requests()
	if !strings.HasSuffix(reqs[1], "&value2=Lumix%20Test") {
		t.Errorf("device name not sent with %%20: %s", reqs[1])
	}
	if !slices.Contains(reqs, "mode=camcmd&value=recmode") {
		t.Errorf("recmode not requested: %v", reqs)
	}
}

func TestAutoConnect(t *testing.T) {
	cam := fakecam.Start()
	defer cam.Close()
	if _, err := lumix.New(cam.Host).State(context.Background()); err != nil {
		t.Fatalf("State should register with the camera on its own: %v", err)
	}
}

func TestCommands(t *testing.T) {
	cam, c := connect(t)
	ctx := context.Background()

	if err := c.Shoot(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.RecordStart(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := c.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(state, lumix.Field{Name: "rec", Value: "on"}) || !slices.Contains(state, lumix.Field{Name: "batt", Value: "3/3"}) {
		t.Errorf("state = %v", state)
	}
	pos, err := c.Focus(ctx, "tele", true)
	if err != nil || len(pos) < 2 || pos[0] != "512" {
		t.Errorf("Focus = %v, %v", pos, err)
	}
	if _, err := c.Focus(ctx, "up", false); err == nil {
		t.Error("bad focus direction accepted")
	}
	if err := c.Zoom(ctx, "stop", false); err != nil {
		t.Error(err)
	}

	s := lumix.LookupSetting("shutter")
	raw, _ := s.Encode("1/60")
	if err := c.SetSetting(ctx, s.Type, raw, ""); err != nil {
		t.Fatal(err)
	}
	got, _, err := c.GetSetting(ctx, "shtrspeed")
	if err != nil || got != "1536/256" || s.Decode(got) != "1/60" {
		t.Errorf("shutter = %q, %v", got, err)
	}
	if err := c.SetSetting(ctx, "whitebalance", "color_temp", "5500"); err != nil {
		t.Fatal(err)
	}
	if cam.Setting("whitebalance.value2") != "5500" {
		t.Error("value2 not delivered")
	}
	if err := c.SetClock(ctx, time.Date(2019, 4, 20, 13, 55, 0, 0, time.FixedZone("", 3600))); err != nil {
		t.Fatal(err)
	}
	if got := cam.Setting("clock"); got != "20190420125500+0100" {
		t.Errorf("clock = %q", got)
	}
	if v, v2, err := c.GetSetting(ctx, "drivemode"); err != nil || v != "burst" || v2 != "h" {
		t.Errorf("drivemode = %q %q, %v", v, v2, err)
	}
	if _, _, err := c.GetSetting(ctx, "nonsense"); err == nil {
		t.Error("unknown setting should fail")
	}
	want := []string{"mode=camcmd&value=capture", "mode=camcmd&value=capture_cancel", "mode=camcmd&value=video_recstart",
		"mode=camctrl&type=focus&value=tele-fast", "mode=camcmd&value=zoomstop", "mode=setsetting&type=shtrspeed&value=1536%2F256"}
	reqs := cam.Requests()
	for _, w := range want {
		if !slices.Contains(reqs, w) {
			t.Errorf("camera never saw %s", w)
		}
	}
}

func TestRecordingWithoutRemoteStop(t *testing.T) {
	cam, c := connect(t)
	cam.NoRecordStop = true
	ctx := context.Background()
	if err := c.RecordFor(ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if cam.Setting("videorectime") != "10" {
		t.Errorf("clip length = %q", cam.Setting("videorectime"))
	}
	if err := c.RecordStop(ctx); err != lumix.ErrNoRecordStop {
		t.Errorf("RecordStop = %v", err)
	}
	if err := c.RecordFor(ctx, time.Second); err == nil {
		t.Error("clip shorter than the camera's minimum accepted")
	}
}

func TestMenu(t *testing.T) {
	_, c := connect(t)
	m, err := c.Menu(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Model != "GH3" || len(m.Settings) != 5 {
		t.Fatalf("model %q, %d settings", m.Model, len(m.Settings))
	}
	af := m.Setting("afmode")
	if af.Title != "AF Mode" || af.Options[0].Title != "1-Area" || af.Enabled() {
		t.Errorf("afmode should carry English titles and be disabled with its group: %+v", af)
	}
	iso := m.Setting("iso")
	if len(iso.Options) != 5 || !iso.Options[1].Enabled || iso.Options[2].Enabled {
		t.Errorf("iso options = %+v", iso.Options)
	}
	if ps := m.Setting("pictsize"); len(ps.Options) != 2 || !ps.Options[0].Enabled || ps.Options[0].Title != "L 16M" {
		t.Errorf("duplicate picture sizes should merge, enabled if either is: %+v", ps.Options)
	}
	wb := m.Setting("whitebalance").Options[1]
	if !wb.Param || wb.Value != "color_temp" || wb.Value2 != "" || wb.Min != "2500" || wb.Current2 != "3000" {
		t.Errorf("colour temperature option = %+v", wb)
	}
	if d := m.Setting("drivemode").Options[1]; d.Value != "burst" || d.Value2 != "h" || d.Title != "Burst H" {
		t.Errorf("drivemode option = %+v", d)
	}
	if on, known := m.ItemEnabled("menu_item_id_shutter_speed"); on || !known {
		t.Error("shutter speed should be known and disabled")
	}
}

func TestLiveView(t *testing.T) {
	_, c := connect(t)
	// Pick a free UDP port.
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := probe.LocalAddr().(*net.UDPAddr).Port
	probe.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := lumix.NewStream(c, port)
	done := make(chan error, 1)
	go func() { done <- st.Run(ctx) }()

	var seq uint64
	for i := 0; i < 3; i++ {
		frame, n, err := st.Next(ctx, seq)
		if err != nil {
			t.Fatal(err)
		}
		if n <= seq {
			t.Fatalf("sequence did not advance: %d -> %d", seq, n)
		}
		seq = n
		img, err := jpeg.Decode(bytes.NewReader(frame))
		if err != nil {
			t.Fatalf("frame %d is not a JPEG: %v", i, err)
		}
		if img.Bounds().Dx() != 64 {
			t.Fatalf("unexpected frame size %v", img.Bounds())
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Next(context.Background(), seq+1000); err != lumix.ErrStreamClosed {
		t.Errorf("Next after stop = %v", err)
	}
}

func TestExtractJPEG(t *testing.T) {
	if lumix.ExtractJPEG([]byte{0, 1, 2, 0xFF, 0xD8}) != nil {
		t.Error("truncated packet should yield nothing")
	}
	pkt := fakecam.Frame(1)
	if got := lumix.ExtractJPEG(pkt); len(got) != len(pkt)-148 {
		t.Errorf("JPEG found at wrong offset: %d of %d bytes", len(got), len(pkt))
	}
}
