# GH3 findings

What a Panasonic DMC-GH3 (firmware 2.11) answers over WiFi, recorded with
`lumixctl probe` and a few manual requests in December 2026. The camera was
joined to a home network ("Via Network"), in manual focus, with a lens
reporting f/1.7 to f/22. The menu had aperture changeable and shutter speed
not, which suggests aperture priority.

These are properties of the model and firmware, so another GH3 should behave
the same. What is *selectable* at a given moment still depends on the mode
dial, lens and other settings; `lumixctl probe` shows the current picture.

All requests are `GET http://CAMERA/cam.cgi?...`. The camera always answers
HTTP 200; the outcome is in the body.

## Result codes seen

| code | meaning as observed |
|---|---|
| `ok` | done |
| `err_param` | unknown command, type or value |
| `err_reject` | known, but not allowed in the current state (e.g. flash with no flash raised) |
| `err_non_support` | recognised but not supported in this mode or connection |
| `err_critical` | reading `creativectrl` outside Creative Control mode |
| `err_busy` | documented by libgphoto2; not seen in this session |

## Connecting

- `mode=accctrl&type=req_acc&value=...&value2=NAME` answers `err_non_support`
  when the camera is on a home network. No registration is needed; commands
  work immediately. (lumix-link-desktop reports that the camera does ask for
  confirmation when the computer joins the camera's own access point.)
- `mode=camcmd&value=recmode` answers `ok` and is enough to start.
- SSDP discovery works: the camera answers an `M-SEARCH` for
  `urn:schemas-upnp-org:device:MediaServer:1` with
  `SERVER: Linux/4.0 UPnP/1.0 Panasonic-UPnP-MW/1.0`.
- A request takes about 50 ms.

## State (`mode=getstate`)

```xml
<camrply><result>ok</result><state>
  <batt>3/3</batt>
  <cammode>rec</cammode>
  <remaincapacity>3383</remaincapacity>
  <sdcardstatus>write_enable</sdcardstatus>
  <sd_memory>set</sd_memory>
  <video_remaincapacity>4797</video_remaincapacity>
  <rec>off</rec>
  <burst_interval_status>off</burst_interval_status>
  <sd_access>off</sd_access>
  <rem_disp_typ>num</rem_disp_typ>
  <version>D2.11</version>
</state></camrply>
```

- `rec` and `sd_access` turn `on` while a clip records;
  `video_remaincapacity` (seconds) counts down.
- `batt` and `remaincapacity` read `-1/3` and `-1` for a while during the
  session and `3/3` and `3383` later. The cause was not established.

## Information (`mode=getinfo&type=...`)

- `capability`: model name and short lists of commands and settings. The lists
  are incomplete and partly stale (they omit `video_recstart`, which works, and
  describe settings the menu does not have). Not a reliable guide.
- `allmenu` (about 120 kB): the full static menu. Every setting command with
  its `cmd_type`, `cmd_value` and optional `cmd_value2`, plus titles in several
  languages. This is the authoritative list and the source of the tables below.
- `curmenu` (about 12 kB): one line per menu item with `enable="yes|no"`, and
  the current value on some group items. A greyed-out group (`enable="no"`)
  can contain items still marked `yes`; treat the group flag as overriding.
  The white balance item also carries the current Kelvin value (`option2`).
- `lens`: CSV, here `ok,2304/256,392/256,3072/256,0/256,0,off,25,25,on,128/1024`.
  Fields 1 to 3 are smallest aperture (f/22), widest aperture (f/1.7) and
  fastest shutter (1/4000). The two `25`s are probably the focal length range
  in mm. The rest is not identified.

## Reading settings (`mode=getsetting&type=...`)

```xml
<camrply><result>ok</result><settingvalue iso="200"></settingvalue></camrply>
<camrply><result>ok</result><settingvalue drivemode="autobracket">3shot_1/3ev</settingvalue></camrply>
```

The value is an attribute named after the type; a second part, when there is
one, is the element text.

| type | example | note |
|---|---|---|
| `shtrspeed` | `1792/256` | 1/125; see encoding below |
| `focal` | `427/256` | aperture, f/1.8 |
| `iso` | `200` | |
| `exposure` | `0` | thirds of a stop as fractions: `-1/3`, `5/3` |
| `whitebalance` | `auto` | |
| `focusmode` | `mf` | `afs`, `aff`, `afc`, `mf`; not in the menu |
| `afmode` | `pinpoint` | |
| `lightmetering` | `multi` | |
| `colormode` | `standard` + `0/0/0/0` | |
| `quality` | `fine` | |
| `pictsize` | `12m` | |
| `aspectratio` | `4:3` | `curmenu` said `16:9` at the same moment |
| `videoquality` | `mov_60p_50mbps` | |
| `videorectime` | `60` | |
| `drivemode` | `autobracket` + `3shot_1/3ev` | while `curmenu` offered only single shot |
| `flash` | `forcedflashoff` | |
| `liveviewsize` | `vga` / `qvga` | read differently on two occasions with no write between |
| `mf_asst` | `off` | |
| `mf_asst_mag` | `1` | |
| `ex_tele_conv` | `off` | |
| `selftimer` | `10sec` | |
| `sceneguide` | `portrait` | |

Not readable: `clock` (`err_non_support`), `creativectrl` (`err_critical`),
`device_name`, `peaking`, `touch_type`, `burst` (all `err_param`).

## Writing settings (`mode=setsetting&type=...&value=...[&value2=...]`)

Writing every setting above back to its current value was accepted, except
`flash` (`err_reject`, greyed out at the time). Changing values from the web
remote works. `shtrspeed` and `afmode` accepted a same-value write although
the menu marked them not changeable (aperture priority, manual focus);
whether a different value would be taken was not tested.

### Shutter and aperture encoding

Both are fixed point fractions `N/256`:

- shutter: `N/256 = log2(1/seconds)`; 1/250 s is `2048/256`, 2 s is `-256/256`
- aperture: `N/256 = 2 * log2(f-number)`; f/4 is `1024/256`

in third stops, `N = ceil(256 * k / 3)`. The lens's widest aperture can be off
that grid (`392/256` for f/1.7). Neither setting is enumerated in the menu;
`curmenu` only says whether each is changeable (`menu_item_id_shutter_speed`,
`menu_item_id_aperture`).

## Settings and values in the menu

From `allmenu`. `<n>` is a number supplied by the caller.

### `creativectrl`

Only with the mode dial on Creative Control. Reading it elsewhere gives `err_critical`.

| value | camera's label |
|---|---|
| `pop` | Expressive |
| `retro` | Retro |
| `high_key` | High Key |
| `low_key` | Low Key |
| `sepia` | Sepia |
| `dynamic_monochro` | Dynamic Monochrome |
| `impressive_art` | Impressive Art |
| `high_dynamic` | High Dynamic |
| `cross_proc` | Cross Process |
| `toy_photo` | Toy Effect |
| `diorama` | Miniature Effect |
| `soft_focus` | Soft Focus |
| `cross_filter` | Star Filter |
| `one_point_color` | One Point Color |

### `sceneguide`

Only with the mode dial on Scene Guide.

| value | camera's label |
|---|---|
| `portrait` | Clear Portrait |
| `clear_skin` | Silky Skin |
| `backlight_portrait` | Backlit Softness |
| `backlight_strobe` | Clear in Backlight |
| `warm_portrait` | Relaxing Tone |
| `kids` | Sweet Child&apos;s Face |
| `landscape` | Distinct Scenery |
| `blue_sky` | Bright Blue Sky |
| `magic_hour` | Romantic Sunset Glow |
| `sunset` | Vivid Sunset Glow |
| `shimmering_water` | Glistening Water |
| `night` | Clear Nightscape |
| `cool_night` | Cool Night Sky |
| `warm_night` | Warm Glowing Nightscape |
| `longexpo_night` | Artistic Nightscape |
| `illumination` | Glittering Illuminations |
| `night_portrait` | Clear Night Portrait |
| `flower` | Soft Image of a Flower |
| `cooking` | Appetizing Food |
| `sweets` | Cute Dessert |
| `pet` | Freeze Animal Motion |
| `sports` | Clear Sports Shot |
| `monochrome` | Monochrome |

### `afmode`

| value | camera's label |
|---|---|
| `facedetection` | Face Detection |
| `aftracking` | AF Tracking |
| `23area` | 23-Area |
| `1area` | 1-Area |
| `pinpoint` | Pinpoint |

### `colormode`

Photo style. The second value is the style adjustment, read back as `0/0/0/0`.

| value | camera's label |
|---|---|
| `standard <n>` | Standard |
| `vivid <n>` | Vivid |
| `natural <n>` | Natural |
| `bw <n>` | Monochrome |
| `scenery <n>` | Scenery |
| `portrait <n>` | Portrait |
| `custom <n>` | Custom |

### `flash`

Refused (`err_reject`) with no flash raised.

| value | camera's label |
|---|---|
| `iauto` | iAuto |
| `forcedflashon` | Forced Flash On |
| `forced_on_redeye` | Forced On/Red-Eye |
| `slowsync` | Slow Sync. |
| `slowsyncredeye` | Slow Sync./Red-Eye |
| `forcedflashoff` | Forced Flash Off |

### `aspectratio`

| value | camera's label |
|---|---|
| `4:3` | 4:3 |
| `3:2` | 3:2 |
| `16:9` | 16:9 |
| `1:1` | 1:1 |

### `pictsize`

Which sizes are offered depends on aspect ratio and extra tele conversion.

| value | camera's label |
|---|---|
| `16m` | L 16M |
| `14m` | L 14M |
| `12m` | L 12M |
| `8m` | M 8M |
| `7m` | M 7M |
| `6m` | M 6M |
| `4m` | S 4M |
| `3.5m` | S 3.5M |
| `3m` | S 3M |
| `2m` | S 2M |

### `quality`

| value | camera's label |
|---|---|
| `fine` | Fine |
| `standard` | Standard |
| `raw_fine` | RAW+Fine |
| `raw_standard` | RAW+Standard |
| `raw` | RAW |
| `mpo_fine` | 3D+Fine |
| `mpo_standard` | 3D+Standard |

### `lightmetering`

| value | camera's label |
|---|---|
| `multi` | Multi Metering |
| `center` | Center Weighted |
| `spot` | Spot |

### `videoquality`

| value | camera's label |
|---|---|
| `avchd_60p_28mbps` | AVCHD Progressive(1080,60P) |
| `avchd_60i_17mbps` | AVCHD(1080,60i) |
| `avchd_30p_24mbps` | AVCHD(1080,30p) |
| `avchd_24p_24mbps` | AVCHD Lite(1080,24p) |
| `mp4_60p_28mbps` | MP4(1080,60p) |
| `mp4_30p_20mbps` | MP4(1080,30p) |
| `mp4_24p_24mbps` | MP4(1080,24p) |
| `mp4_30p_10mbps` | MP4(720,30p) |
| `mp4_30p_4mbps` | MP4(480,30p) |
| `mov_60p_50mbps` | MOV(1080,60p) |
| `mov_30p_72mbps` | MOV(1080,30p,ALL-INTRA) |
| `mov_30p_50mbps` | MOV(1080,30p) |
| `mov_24p_72mbps` | MOV(1080,24p,ALL-INTRA) |
| `mov_24p_50mbps` | MOV(1080,24p) |
| `mov_24p_24mbps` | MOV(1080,24p) |
| `mov_60p_72mbps` | MOV(720,60p,ALL-INTRA) |

### `videorectime`

Length in seconds of a remotely started clip; see Video below.

| value | camera's label |
|---|---|
| `<n>` (2 to unlimited, step 1) | Recording time |

### `liveviewsize`

| value | camera's label |
|---|---|
| `vga` | VGA |
| `qvga` | QVGA |

### `exposure`

`-5` `-14/3` `-13/3` `-4` `-11/3` `-10/3` `-3` `-8/3` `-7/3` `-2` `-5/3` `-4/3` `-1` `-2/3` `-1/3` `0` `1/3` `2/3` `1` `4/3` `5/3` `2` `7/3` `8/3` `3` `10/3` `11/3` `4` `13/3` `14/3` `5`

### `iso`

Only the values matching the camera's ISO increment setting are selectable (full stops on the test camera).

`auto` `i_iso` `125` `160` `200` `250` `320` `400` `500` `640` `800` `1000` `1250` `1600` `2000` `2500` `3200` `4000` `5000` `6400` `8000` `10000` `12800` `16000` `20000` `25600`

### `whitebalance`

`color_temp` takes the Kelvin value as `value2`.

| value | camera's label |
|---|---|
| `auto` | Auto White Balance |
| `daylight` | Daylight |
| `cloudy` | Cloudy |
| `shade` | Shade |
| `halogen` | Incandescent |
| `flash` | Flash |
| `white_set1` | White Set 1 |
| `white_set2` | White Set 2 |
| `white_set3` | White Set 3 |
| `white_set4` | White Set 4 |
| `color_temp <n>` (2500 to 10000, step 100) | Color Temperature |

### `drivemode`

Two-part values: the second word is `value2`.

| value | camera's label |
|---|---|
| `normal` | Single |
| `burst sh` | SH |
| `burst h` | H |
| `burst m` | M |
| `burst l` | L |
| `autobracket 3shot_1/3ev` | 3 1/3 |
| `autobracket 3shot_2/3ev` | 3 2/3 |
| `autobracket 3shot_1ev` | 3 1 |
| `autobracket 5shot_1/3ev` | 5 1/3 |
| `autobracket 5shot_2/3ev` | 5 2/3 |
| `autobracket 5shot_1ev` | 5 1 |
| `autobracket 7shot_1/3ev` | 7 1/3 |
| `autobracket 7shot_2/3ev` | 7 2/3 |
| `autobracket 7shot_1ev` | 7 1 |
| `selftimer 10sec` | 10sec. |
| `selftimer 10sec3shot` | 10s / 3pictures |
| `selftimer 2sec` | 2sec. |

## Shooting

- `mode=camcmd&value=capture` then `capture_cancel`: both `ok`.
- Commands the camera advertises in `capability`: `capture`, `tele-normal`,
  `tele-fast`, `wide-normal`, `wide-fast`, `zoomstop`, `autoreviewunlock`,
  `touchafrelease`, `playmode`, `recmode`, `poweroff`, and the control
  `touchaf`.

## Video

- `mode=camcmd&value=video_recstart`: `ok`, recording starts.
- `mode=camcmd&value=video_recstop`: **`err_param`**. The GH3 cannot stop a
  clip remotely. A remotely started clip runs for `videorectime` seconds
  (60 in the test, observed to end on time) and stops by itself. The menu
  gives the range as 2 seconds upward with no maximum.

## Live view

- `mode=startstream&value=PORT` makes the camera send UDP datagrams to that
  port on the requesting host, one JPEG per datagram after a binary header;
  the JPEG is found by its `FF D8 FF` marker.
- Polling `getstate` every few seconds keeps it running.
- `liveviewsize` selects `vga` or `qvga`.

## HDMI output and remote control

The two cannot be used together.

- With the camera joined to WiFi but no request sent yet, HDMI output works.
- The first `cam.cgi` request of any kind, even `mode=getstate`, switches the
  camera into remote control and HDMI output goes blank at once.
- It stays blank after the client stops: stopping the live view stream
  (`stopstream`), sending nothing further, `camcmd` `playmode` and `recmode`
  all leave it off. `recmode` brings the preview back on the camera's own
  screen, but not on HDMI.
- No command is known that leaves remote control while staying connected.
  Ending the WiFi connection on the camera is the way back.
- Nothing in the menu saves or recalls the custom modes (C1 to C3) or reads
  the mode dial, so on-camera presets cannot be managed over WiFi.

For an HDMI workflow, set the camera up over WiFi (or keep the setup in a
custom mode), then end the WiFi connection before using the HDMI feed.

## Not tested

One-shot autofocus, manual focus steps (`camctrl`/`focus`), touch AF, power
zoom (no such lens attached), setting the clock, playback mode and browsing
or downloading pictures.
