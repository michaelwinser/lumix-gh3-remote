package lumix

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Shutter speed and aperture travel as APEX-style fixed point fractions
// "N/256":
//
//	shutter:  N/256 = log2(1/seconds)   so 1/250 s = 2048/256, 2 s = -256/256
//	aperture: N/256 = 2*log2(f-number)  so f/4 = 1024/256, f/5.6 = 1280/256
//
// The camera works in third stops, with N = ceil(256*k/3) for the k-th third
// stop. The nominal markings (1/250, f/5.6) are not exact powers of two, so
// conversion goes through the tables below rather than through the logarithm.

// Nominal third-stop series, indexed by thirds of a stop away from 1.
var (
	timeSeries = []string{"1", "1.3", "1.6", "2", "2.5", "3.2", "4", "5", "6", "8", "10", "13", "15", "20", "25",
		"30", "40", "50", "60", "80", "100", "125", "160", "200", "250", "320", "400", "500", "640", "800",
		"1000", "1300", "1600", "2000", "2500", "3200", "4000", "5000", "6400", "8000", "10000", "13000", "16000"}
	apertureSeries = []string{"1", "1.1", "1.2", "1.4", "1.6", "1.8", "2", "2.2", "2.5", "2.8", "3.2", "3.5", "4",
		"4.5", "5", "5.6", "6.3", "7.1", "8", "9", "10", "11", "13", "14", "16", "18", "20", "22"}
)

const longestShutterThirds = 18 // 60 s

func thirds(k int) int { return int(math.Ceil(256 * float64(k) / 3)) }

func raw256(n int) string { return strconv.Itoa(n) + "/256" }

func parse256(s string) (int, bool) {
	num, ok := strings.CutSuffix(strings.TrimSpace(s), "/256")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(num)
	return n, err == nil
}

// nearestThird returns the third-stop index for n if n is within rounding
// distance of one.
func nearestThird(n int) (int, bool) {
	k := int(math.Round(float64(n) * 3 / 256))
	return k, abs(thirds(k)-n) <= 2
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// EncodeShutter converts "1/250", "0.5s", `2"` or "2s" to the camera value.
// A value already in "N/256" form is passed through.
func EncodeShutter(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if _, ok := parse256(s); ok {
		return s, nil
	}
	if d, ok := strings.CutPrefix(s, "1/"); ok {
		if k := indexOf(timeSeries, d); k >= 0 {
			return raw256(thirds(k)), nil
		}
		if f, err := strconv.ParseFloat(d, 64); err == nil && f > 0 {
			return raw256(int(math.Round(256 * math.Log2(f)))), nil
		}
		return "", fmt.Errorf("bad shutter speed %q", s)
	}
	sec, ok := strings.CutSuffix(s, "s")
	if !ok {
		sec, ok = strings.CutSuffix(s, `"`)
	}
	if ok {
		if k := indexOf(timeSeries, sec); k >= 0 && k <= longestShutterThirds {
			return raw256(thirds(-k)), nil
		}
		if f, err := strconv.ParseFloat(sec, 64); err == nil && f > 0 {
			return raw256(int(math.Round(-256 * math.Log2(f)))), nil
		}
	}
	return "", fmt.Errorf("bad shutter speed %q: write 1/250 for a fraction of a second or 2s for whole seconds", s)
}

// DecodeShutter renders a camera shutter value as "1/250" or "2s".
func DecodeShutter(raw string) string {
	n, ok := parse256(raw)
	if !ok {
		return raw
	}
	if k, ok := nearestThird(n); ok && k < len(timeSeries) && -k <= longestShutterThirds {
		switch {
		case k > 0:
			return "1/" + timeSeries[k]
		default:
			return timeSeries[-k] + "s"
		}
	}
	if n > 16000 { // out-of-band markers such as 16384/256
		return raw
	}
	sec := math.Pow(2, -float64(n)/256)
	if sec < 1 {
		return fmt.Sprintf("1/%.0f", 1/sec)
	}
	return fmt.Sprintf("%.1fs", sec)
}

// EncodeAperture converts "5.6", "f5.6" or "f/5.6" to the camera value.
func EncodeAperture(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if _, ok := parse256(s); ok {
		return s, nil
	}
	num := strings.TrimPrefix(strings.TrimPrefix(s, "f"), "/")
	if k := indexOf(apertureSeries, num); k >= 0 {
		return raw256(thirds(k)), nil
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0.5 || f > 128 {
		return "", fmt.Errorf("bad aperture %q: write it like 5.6 or f/5.6", s)
	}
	return raw256(int(math.Round(512 * math.Log2(f)))), nil
}

// DecodeAperture renders a camera aperture value as "f/5.6".
func DecodeAperture(raw string) string {
	n, ok := parse256(raw)
	if !ok {
		return raw
	}
	if k, ok := nearestThird(n); ok && k >= 0 && k < len(apertureSeries) {
		return "f/" + apertureSeries[k]
	}
	return "f/" + strconv.FormatFloat(math.Round(math.Pow(2, float64(n)/512)*10)/10, 'f', -1, 64)
}

// EncodeExposure converts exposure compensation in EV ("-1", "+0.7", "1/3",
// "-2/3") to the camera's thirds notation ("-1", "2/3", "1/3", "-2/3").
func EncodeExposure(s string) (string, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "+")
	var t int // thirds of a stop
	if num, ok := strings.CutSuffix(s, "/3"); ok {
		n, err := strconv.Atoi(num)
		if err != nil {
			return "", fmt.Errorf("bad exposure compensation %q", s)
		}
		t = n
	} else {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.Abs(f) > 5 {
			return "", fmt.Errorf("bad exposure compensation %q: write it in EV, like -1, 0.7 or 2/3", s)
		}
		t = int(math.Round(f * 3))
	}
	if t%3 == 0 {
		return strconv.Itoa(t / 3), nil
	}
	return strconv.Itoa(t) + "/3", nil
}

// DecodeExposure renders the camera's exposure compensation as "+1.3 EV".
func DecodeExposure(raw string) string {
	num, den, _ := strings.Cut(raw, "/")
	n, err := strconv.Atoi(num)
	d := 1
	if den != "" && err == nil {
		d, err = strconv.Atoi(den)
	}
	if err != nil || d == 0 {
		return raw
	}
	if n == 0 {
		return "0 EV"
	}
	return fmt.Sprintf("%+.1f EV", float64(n)/float64(d))
}

// Option is one selectable value of a setting.
type Option struct {
	Value string `json:"value"` // raw camera value; "value value2" for two-part settings
	Label string `json:"label"`
}

// Setting describes a camera setting that can be read and written.
type Setting struct {
	Type    string   `json:"type"`  // cam.cgi type= name
	Alias   string   `json:"alias"` // friendlier name accepted on the command line
	Label   string   `json:"label"`
	Options []Option `json:"options"`
	encode  func(string) (string, error)
	decode  func(string) string
}

func plain(vals ...string) []Option {
	opts := make([]Option, len(vals))
	for i, v := range vals {
		opts[i] = Option{v, v}
	}
	return opts
}

// Settings lists the settings this program knows how to present. Which values
// a body accepts depends on the model, lens and mode dial; the lists are a
// fallback for when the camera's own menu (see Menu) is not available. Any other
// setting can still be reached by its raw type name.
var Settings = buildSettings()

func buildSettings() []Setting {
	var shutter, aperture, exposure []Option
	for k := 39; k >= -longestShutterThirds; k-- { // 1/8000 .. 60 s
		v := raw256(thirds(k))
		shutter = append(shutter, Option{v, DecodeShutter(v)})
	}
	for k := range apertureSeries {
		v := raw256(thirds(k))
		aperture = append(aperture, Option{v, DecodeAperture(v)})
	}
	for t := -15; t <= 15; t++ {
		v, _ := EncodeExposure(strconv.Itoa(t) + "/3")
		exposure = append(exposure, Option{v, DecodeExposure(v)})
	}
	return []Setting{
		{Type: "shtrspeed", Alias: "shutter", Label: "Shutter speed", Options: shutter, encode: EncodeShutter, decode: DecodeShutter},
		{Type: "focal", Alias: "aperture", Label: "Aperture", Options: aperture, encode: EncodeAperture, decode: DecodeAperture},
		{Type: "iso", Label: "ISO", Options: plain("auto", "i_iso", "100", "125", "160", "200", "250", "320", "400", "500", "640", "800",
			"1000", "1250", "1600", "2000", "2500", "3200", "4000", "5000", "6400", "8000", "10000", "12800", "25600")},
		{Type: "exposure", Alias: "ev", Label: "Exposure comp.", Options: exposure, encode: EncodeExposure, decode: DecodeExposure},
		{Type: "whitebalance", Alias: "wb", Label: "White balance", Options: plain("auto", "daylight", "cloudy", "shade", "halogen", "flash",
			"white_set1", "white_set2", "white_set3", "white_set4", "color_temp")},
		{Type: "focusmode", Label: "Focus mode", Options: plain("afs", "aff", "afc", "mf")},
		{Type: "afmode", Label: "AF area", Options: plain("facedetection", "aftracking", "23area", "1area", "pinpoint")},
		{Type: "lightmetering", Alias: "metering", Label: "Metering", Options: plain("multi", "center", "spot")},
		{Type: "colormode", Alias: "photostyle", Label: "Photo style", Options: plain("standard", "vivid", "natural", "bw", "scenery", "portrait", "custom")},
		{Type: "quality", Label: "Picture quality", Options: plain("fine", "standard", "raw_fine", "raw_standard", "raw")},
		{Type: "pictsize", Label: "Picture size", Options: plain("16m", "8m", "4m")},
		{Type: "aspectratio", Label: "Aspect ratio", Options: plain("4:3", "3:2", "16:9", "1:1")},
		{Type: "videoquality", Label: "Video quality", Options: plain(
			"mov_24p_72mbps", "mov_24p_50mbps", "mov_30p_72mbps", "mov_30p_50mbps", "mov_60p_50mbps",
			"mp4_30p_20mbps", "mp4_30p_10mbps", "mp4_30p_4mbps",
			"avchd_24p_24mbps", "avchd_30p_24mbps", "avchd_60p_28mbps", "avchd_60i_17mbps",
			"mp4_24p_100mbps_4k", "mp4_25p_100mbps_4k", "mp4_30p_100mbps_4k", "mp4_50p_28mbps", "mp4_25p_20mbps", "avchd_50p_28mbps")},
		{Type: "videorectime", Label: "Video clip length (s)"},
		{Type: "drivemode", Alias: "drive", Label: "Drive mode", Options: []Option{{"normal", "normal"}, {"burst sh", "burst SH"},
			{"burst h", "burst H"}, {"burst m", "burst M"}, {"burst l", "burst L"}, {"selftimer 10sec", "self timer 10 s"}, {"selftimer 2sec", "self timer 2 s"}}},
		{Type: "flash", Label: "Flash", Options: plain("iauto", "forcedflashon", "forced_on_redeye", "slowsync", "slowsyncredeye", "forcedflashoff")},
		{Type: "liveviewsize", Label: "Live view size", Options: plain("vga", "qvga")},
	}
}

// LookupSetting finds a setting by type name or alias. Unknown names yield a
// bare setting that passes values through untouched.
func LookupSetting(name string) Setting {
	name = strings.ToLower(name)
	for _, s := range Settings {
		if s.Type == name || (s.Alias != "" && s.Alias == name) {
			return s
		}
	}
	return Setting{Type: name, Label: name}
}

// Encode converts a human-friendly value to the camera's raw value.
func (s Setting) Encode(v string) (string, error) {
	if s.encode == nil {
		return v, nil
	}
	return s.encode(v)
}

// Decode renders a raw camera value for people.
func (s Setting) Decode(raw string) string {
	if s.decode == nil {
		return raw
	}
	return s.decode(raw)
}
