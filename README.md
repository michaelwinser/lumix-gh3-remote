# lumix-gh3-remote

`lumixctl` is a remote control for Panasonic Lumix cameras over WiFi: shooting, video, focus,
zoom, exposure settings, presets and live view, from the command line or from
a local web page. One Go binary, standard library only. Developed and checked
against a GH3; other WiFi Lumix bodies speak the same protocol.

    go install github.com/michaelwinser/lumix-gh3-remote/cmd/lumixctl@latest

    lumixctl                  # web remote at http://127.0.0.1:8080
    lumixctl demo             # same page against a built-in simulated camera
    lumixctl help

`go install` puts the binary in `$(go env GOPATH)/bin`; that directory has to
be on your `PATH`. To build from a checkout instead:

    go build -o lumixctl ./cmd/lumixctl

## Connecting

1. Start WiFi remote control on the camera and join its network from the
   computer (or put both on the same network).
2. The camera is assumed to be at `192.168.54.1`, its address on its own access
   point. Otherwise pass `-host IP` or set `LUMIX_HOST`; `lumixctl discover`
   searches the network.
3. The first time, the camera asks on its screen whether to accept
   "lumixctl". Accept it.

The web remote can be left running without a camera. It checks a connected
camera every 10 seconds and notices when it goes away. A missing camera is
tried six times over about a minute and then left alone; press "Retry now" on
the page once the camera is on the network.

## Commands

    lumixctl state                      battery, mode, shots left, recording
    lumixctl capture                    take a picture
    lumixctl capture -af -hold 3s       autofocus, then hold the shutter 3 s (burst / bulb)
    lumixctl record start -for 30s      a 30 s clip (the GH3 cannot stop a clip early)
    lumixctl record stop                cameras that support it
    lumixctl get                        all readable settings
    lumixctl set shutter 1/250
    lumixctl set aperture 5.6
    lumixctl set iso 400
    lumixctl set ev -0.7
    lumixctl set wb color_temp 5500
    lumixctl focus tele -n 5            five manual-focus steps towards infinity
    lumixctl zoom wide -for 1s          power zoom lenses
    lumixctl clock                      set the camera clock from this computer
    lumixctl snapshot frame.jpg         save one live view frame
    lumixctl info lens | capability | curmenu | allmenu
    lumixctl raw mode=getsetting type=iso    any cam.cgi request

The web remote asks the camera which values each setting can take right now
and greys out the rest (for example shutter speed with the mode dial on A).
`lumixctl settings` lists the built-in fallback values. Settings not in that
list can be set by their raw name: `lumixctl set <type> <value>`.

## Diagnostics

    lumixctl probe                 what the camera supports: state, lens, every
                                   setting, its current value and allowed values
    lumixctl probe -write          also set each setting to the value it already
                                   has, to see whether the camera accepts writes
    lumixctl probe -dump DIR       save the camera's raw replies
    lumixctl -v <command>          log every request and reply

## HDMI

On the GH3, HDMI output goes blank as soon as lumixctl sends its first request
and stays off until the WiFi connection is ended on the camera. Remote control
and an HDMI feed cannot be used at the same time; see
[docs/GH3.md](docs/GH3.md#hdmi-output-and-remote-control).

## Presets

A preset is a snapshot of the camera's settings that can be applied later.

    lumixctl preset save studio              everything the camera reports
    lumixctl preset save exp shutter aperture iso    only the settings named
    lumixctl preset load studio              apply it
    lumixctl preset list | show studio | delete studio

    lumixctl -preset studio                  apply, then open the web remote
    lumixctl -preset studio capture          apply, then shoot

The web remote has the same Save and Apply controls. Settings the camera
refuses (for example shutter speed with the mode dial on A) are reported and
the rest are still applied.

Presets are JSON files of raw camera values in
`~/Library/Application Support/lumixctl/presets` on macOS (`$LUMIXCTL_PRESETS`
overrides the directory) and can be edited by hand. A value may carry a second
parameter after a space: `"whitebalance": "color_temp 5500"`.

Live view arrives as UDP on port 49199 (`-stream-port` to change). If the
picture stays black, allow incoming connections for lumixctl in the firewall.

## Protocol notes

Everything is `GET http://CAMERA/cam.cgi?mode=...`; see `lumix/client.go`.
Panasonic does not document this protocol; see [Sources](#sources) for where
it comes from.

- Shutter and aperture are APEX fixed point, `N/256`: shutter
  `N/256 = log2(1/seconds)`, aperture `N/256 = 2*log2(f-number)`, in third
  stops with `N = ceil(256*k/3)`.
- The shutter table in lumix-link-desktop's `Control.html` (and in libgphoto2)
  mislabels long exposures: from "5s" on, every
  entry is one third-stop longer than its label ("30s" sends 40 s). lumixctl
  computes the values instead.
- The camera answers HTTP 200 for everything; errors are in the body
  (`err_busy`, `err_param`, `err_reject`, `err_unsuitable_app`).

- `getinfo allmenu` is the camera's own list of every setting command and
  value it accepts, with titles; `getinfo curmenu` says which are selectable
  now. lumixctl builds its settings panel from these (`lumix/menu.go`).

## Status

Everything observed on the GH3 (replies, every setting and value its menu
lists, what is unsupported) is written up in [docs/GH3.md](docs/GH3.md).

Checked against a GH3 (firmware 2.11) on a home network: connecting, state,
live view, discovery, reading and writing settings, capture and video start.
The GH3 rejects `video_recstop`: a clip runs for `videorectime` seconds. On that setup the camera answers
`err_non_support` to the access request and needs no registration. The tests
run against a simulated camera (`lumix/fakecam`).

## Sources

lumixctl is an independent program; no code is taken from these projects. The
protocol knowledge comes from them and from questioning a GH3 directly
(`lumixctl probe`).

- [peci1/lumix-link-desktop](https://github.com/peci1/lumix-link-desktop), an
  HTML page and Java live view viewer for the GH3, itself a fork of the program
  lenuisible posted on the
  [personal-view forum](http://www.personal-view.com/talks/discussion/6703/control-your-gh3-from-a-web-browser-now-with-video-/p1).
  Source of the basic commands, the setting names and the live view format.
- [libgphoto2 `camlibs/lumix`](https://github.com/gphoto/libgphoto2/tree/master/camlibs/lumix)
  by Robert Hasson and Marcus Meissner. Source of the reply formats and the
  access request.
- [cleverfox/lumixproto](https://github.com/cleverfox/lumixproto), notes on
  the GX80. Source of exposure compensation, one-shot AF and the pairing
  request with a UUID.
- [palmdalian/python_lumix_control](https://github.com/palmdalian/python_lumix_control).
  Source of the wider aperture table and the focus reply format.

## License

MIT; see [LICENSE](LICENSE).
