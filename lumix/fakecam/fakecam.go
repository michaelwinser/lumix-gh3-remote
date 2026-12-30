// Package fakecam simulates enough of a Lumix camera's WiFi interface to test
// against: cam.cgi with access control, settings, state, and a UDP live view.
package fakecam

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"time"
)

// Camera is a simulated camera. Host is what a client should connect to.
type Camera struct {
	Host string
	// PromptsBeforeAccept makes the first N access requests answer
	// "ok_under_research_no_msg", as a real camera does while its
	// accept/reject prompt is on screen.
	PromptsBeforeAccept int
	// Refuse names a setting type the camera rejects with err_reject, as
	// happens when the mode dial does not allow changing it.
	Refuse string
	// NoRecordStop makes the camera reject video_recstop, as a GH3 does.
	NoRecordStop bool

	srv *httptest.Server

	mu       sync.Mutex
	accepted bool
	log      []string
	settings map[string]string
	rec      bool
	stream   context.CancelFunc
}

// Start launches the simulated camera on a loopback port.
func Start() *Camera { return StartAt("127.0.0.1:0") }

// StartAt launches the simulated camera on a given address.
func StartAt(addr string) *Camera {
	c := &Camera{settings: map[string]string{
		"shtrspeed": "2048/256", "focal": "1280/256", "iso": "auto", "exposure": "0",
		"whitebalance": "auto", "focusmode": "afs", "afmode": "1area",
		"drivemode": "burst", "drivemode.value2": "h", "pictsize": "12m",
	}}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	c.srv = httptest.NewUnstartedServer(http.HandlerFunc(c.handle))
	c.srv.Listener = ln
	c.srv.Start()
	c.Host = ln.Addr().String()
	return c
}

// Close shuts the camera down.
func (c *Camera) Close() {
	c.mu.Lock()
	if c.stream != nil {
		c.stream()
	}
	c.mu.Unlock()
	c.srv.Close()
}

// Requests returns the raw query strings received so far.
func (c *Camera) Requests() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.log...)
}

// Setting returns the camera's current raw value for a setting.
func (c *Camera) Setting(typ string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.settings[typ]
}

func xmlReply(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n<camrply>" + inner + "</camrply>\n"
}

func (c *Camera) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/cam.cgi" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	mode, typ, value := q.Get("mode"), q.Get("type"), q.Get("value")
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log = append(c.log, r.URL.RawQuery)
	ok := xmlReply("<result>ok</result>")

	if mode == "accctrl" {
		if c.PromptsBeforeAccept > 0 {
			c.PromptsBeforeAccept--
			fmt.Fprint(w, "ok_under_research_no_msg")
			return
		}
		c.accepted = true
		fmt.Fprint(w, "ok,DMC-GH3")
		return
	}
	if !c.accepted {
		fmt.Fprint(w, xmlReply("<result>err_unsuitable_app</result>"))
		return
	}
	switch mode {
	case "getstate":
		rec := "off"
		if c.rec {
			rec = "on"
		}
		fmt.Fprint(w, xmlReply("<result>ok</result><state><batt>3/3</batt><cammode>rec</cammode><remaincapacity>1234</remaincapacity>"+
			"<sdcardstatus>write_enable</sdcardstatus><rec>"+rec+"</rec><version>D1.20</version></state>"))
	case "camcmd":
		switch value {
		case "video_recstart":
			c.rec = true
		case "video_recstop":
			if c.NoRecordStop {
				fmt.Fprint(w, xmlReply("<result>err_param</result>"))
				return
			}
			c.rec = false
		case "recmode", "playmode", "capture", "capture_cancel", "oneshot_af",
			"tele-fast", "tele-normal", "wide-fast", "wide-normal", "zoomstop":
		default:
			fmt.Fprint(w, xmlReply("<result>err_param</result>"))
			return
		}
		fmt.Fprint(w, ok)
	case "camctrl":
		fmt.Fprint(w, "ok,512,1023,0,0")
	case "getsetting":
		v, found := c.settings[typ]
		if !found {
			fmt.Fprint(w, xmlReply("<result>err_param</result>"))
			return
		}
		fmt.Fprintf(w, xmlReply(`<result>ok</result><settingvalue %s="%s">%s</settingvalue>`), typ, v, c.settings[typ+".value2"])
	case "setsetting":
		if typ == c.Refuse {
			fmt.Fprint(w, xmlReply("<result>err_reject</result>"))
			return
		}
		c.settings[typ] = value
		c.settings[typ+".value2"] = q.Get("value2")
		fmt.Fprint(w, ok)
	case "getinfo":
		if typ == "lens" {
			fmt.Fprint(w, "ok,2304/256,434/256,3122/256,0/256,0,off,12,12,on,128/1024,on")
			return
		}
		switch typ {
		case "capability":
			fmt.Fprint(w, xmlReply("<result>ok</result><productinfo><modelname>GH3</modelname></productinfo><camcmdlist><camcmd>capture</camcmd></camcmdlist>"))
		case "allmenu":
			fmt.Fprint(w, AllMenu)
		case "curmenu":
			fmt.Fprint(w, CurMenu)
		default:
			fmt.Fprint(w, xmlReply("<result>ok</result><"+typ+"></"+typ+">"))
		}
	case "startstream":
		port, err := strconv.Atoi(value)
		if err != nil {
			fmt.Fprint(w, xmlReply("<result>err_param</result>"))
			return
		}
		if c.stream != nil {
			c.stream()
		}
		ctx, cancel := context.WithCancel(context.Background())
		c.stream = cancel
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		go sendFrames(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
		fmt.Fprint(w, ok)
	case "stopstream":
		if c.stream != nil {
			c.stream()
			c.stream = nil
		}
		fmt.Fprint(w, ok)
	default:
		fmt.Fprint(w, xmlReply("<result>err_param</result>"))
	}
}

// Frame builds one live view datagram: an opaque header, then a JPEG.
func Frame(n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x*4 + n*8), uint8(y * 5), 128, 255})
		}
	}
	var buf bytes.Buffer
	header := make([]byte, 148)
	header[0], header[1] = 0xFF, 0x01
	buf.Write(header)
	jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

func sendFrames(ctx context.Context, addr string) {
	conn, err := net.Dial("udp4", addr)
	if err != nil {
		return
	}
	defer conn.Close()
	t := time.NewTicker(40 * time.Millisecond)
	defer t.Stop()
	for n := 0; ; n++ {
		conn.Write(Frame(n))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// AllMenu and CurMenu are cut-down menu documents in the shape a GH3 sends:
// a static definition of every command, and the live enable flags.
const AllMenu = `<?xml version="1.0" encoding="utf-8"?>
<camrply><result>ok</result>
<menuset model="GH3" version="2.0" date="20130218">
<mainmenu><menu>
<item id="menu_item_id_photo_settings" title_id="title_photo_settings" func_type="submenu" >
<menu>
<item id="menu_item_id_afmode" title_id="title_afmode" func_type="select" >
<group>
<item id="menu_item_id_afmode_1area" title_id="title_afmode_1area" cmd_mode="setsetting" cmd_type="afmode" cmd_value="1area" ></item>
<item id="menu_item_id_afmode_pinpoint" title_id="title_afmode_pinpoint" cmd_mode="setsetting" cmd_type="afmode" cmd_value="pinpoint" ></item>
</group>
</item>
<item id="menu_item_id_pctsiz" title_id="title_pctsiz" func_type="select" >
<group>
<item id="menu_item_id_pctsiz_16m" title_id="title_pctsiz_16m" cmd_mode="setsetting" cmd_type="pictsize" cmd_value="16m" ></item>
<item id="menu_item_id_pctsiz_ex16m" title_id="title_pctsiz_ex16m" cmd_mode="setsetting" cmd_type="pictsize" cmd_value="16m" ></item>
<item id="menu_item_id_pctsiz_12m" title_id="title_pctsiz_12m" cmd_mode="setsetting" cmd_type="pictsize" cmd_value="12m" ></item>
</group>
</item>
</menu>
</item>
</menu></mainmenu>
<qmenu><menu>
<item id="menu_item_id_aperture" title_id="title_aperture" func_type="sp_embeded_aperture" ></item>
<item id="menu_item_id_shutter_speed" title_id="title_shutter_speed" func_type="sp_embeded_shutter_speed" ></item>
<item id="menu_item_id_sensitivity" title_id="title_sensitivity" func_type="sp_embeded_sensitivity" >
<group>
<item id="menu_item_id_sensitivity_auto" title_id="title_sensitivity_auto" cmd_mode="setsetting" cmd_type="iso" cmd_value="auto" ></item>
<item id="menu_item_id_sensitivity_200" title_id="title_sensitivity_200" cmd_mode="setsetting" cmd_type="iso" cmd_value="200" ></item>
<item id="menu_item_id_sensitivity_250" title_id="title_sensitivity_250" cmd_mode="setsetting" cmd_type="iso" cmd_value="250" ></item>
<item id="menu_item_id_sensitivity_400" title_id="title_sensitivity_400" cmd_mode="setsetting" cmd_type="iso" cmd_value="400" ></item>
<item id="menu_item_id_sensitivity_800" title_id="title_sensitivity_800" cmd_mode="setsetting" cmd_type="iso" cmd_value="800" ></item>
</group>
</item>
<item id="menu_item_id_whitebalance" title_id="title_whitebalance" func_type="sp_embeded_whitebalance" >
<group>
<item id="menu_item_id_whitebalance_auto" title_id="title_whitebalance_auto" cmd_mode="setsetting" cmd_type="whitebalance" cmd_value="auto" ></item>
<item id="menu_item_id_whitebalance_color_temp" title_id="title_whitebalance_color_temp" func_type="range" min_val="2500" max_val="10000" step_val="100" cmd_mode="setsetting" cmd_type="whitebalance" cmd_value="color_temp" cmd_value2="__value__" ></item>
</group>
</item>
</menu></qmenu>
<drivemode><menu>
<item id="menu_item_id_1shoot" title_id="title_1shoot" cmd_mode="setsetting" cmd_type="drivemode" cmd_value="normal" ></item>
<item id="menu_item_id_burst" title_id="title_burst" func_type="select" >
<group>
<item id="menu_item_id_burst_h" title_id="title_burst_h" cmd_mode="setsetting" cmd_type="drivemode" cmd_value="burst" cmd_value2="h" ></item>
</group>
</item>
</menu></drivemode>
</menuset>
<titlelist model="GH3" version="1.0" date="20130218">
<language code="en" default="yes" >
<title id="title_afmode">AF Mode</title>
<title id="title_afmode_1area">1-Area</title>
<title id="title_pctsiz_16m">L 16M</title>
<title id="title_pctsiz_12m">L 12M</title>
<title id="title_burst_h">Burst H</title>
</language>
<language code="de" >
<title id="title_afmode_1area">1-Feld</title>
</language>
</titlelist>
</camrply>`

const CurMenu = `<?xml version="1.0" encoding="utf-8"?>
<camrply><result>ok</result>
<menuinfo model="GH3" version="2.0" >
<mainmenu>
<item id="menu_item_id_afmode" enable="no" />
<item id="menu_item_id_afmode_1area" enable="yes" />
<item id="menu_item_id_afmode_pinpoint" enable="yes" />
<item id="menu_item_id_pctsiz" enable="yes" value="12m" />
<item id="menu_item_id_pctsiz_16m" enable="no" />
<item id="menu_item_id_pctsiz_ex16m" enable="yes" />
<item id="menu_item_id_pctsiz_12m" enable="yes" />
</mainmenu>
<qmenu>
<item id="menu_item_id_shutter_speed" enable="no" />
<item id="menu_item_id_aperture" enable="yes" />
<item id="menu_item_id_sensitivity" enable="yes" value="200" />
<item id="menu_item_id_sensitivity_auto" enable="yes" />
<item id="menu_item_id_sensitivity_200" enable="yes" />
<item id="menu_item_id_sensitivity_250" enable="no" />
<item id="menu_item_id_sensitivity_400" enable="yes" />
<item id="menu_item_id_sensitivity_800" enable="yes" />
<item id="menu_item_id_whitebalance" enable="yes" value="auto" />
<item id="menu_item_id_whitebalance_auto" enable="yes" option="0/0" />
<item id="menu_item_id_whitebalance_color_temp" enable="yes" option="0/0" option2="3000" />
</qmenu>
<drivemode>
<item id="menu_item_id_1shoot" enable="yes" value="normal" />
<item id="menu_item_id_burst" enable="yes" />
</drivemode>
</menuinfo>
</camrply>`
