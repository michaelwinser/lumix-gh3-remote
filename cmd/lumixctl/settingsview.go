package main

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
)

// optionView is one selectable value as shown to the user.
type optionView struct {
	Value   string `json:"value"` // "value" or "value value2"
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

// settingView is one setting with everything known about it right now:
// current value, whether the camera lets it be changed, and the values the
// camera offers. It feeds the web page and the probe report.
type settingView struct {
	Type    string       `json:"type"`
	Label   string       `json:"label"`
	Value   string       `json:"value"`           // current, "value" or "value value2"; empty if unreadable
	Error   string       `json:"error,omitempty"` // camera's result code when it would not report the value
	Enabled bool         `json:"enabled"`
	Source  string       `json:"source"` // "camera" when options come from the camera's menu, else "built-in"
	Options []optionView `json:"options"`
}

func join2(v, v2 string) string {
	if v2 == "" {
		return v
	}
	return v + " " + v2
}

func num256(s string) (int, bool) {
	n, ok := strings.CutSuffix(s, "/256")
	if !ok {
		return 0, false
	}
	i, err := strconv.Atoi(n)
	return i, err == nil
}

// describeSettings reads every known setting and, where the camera publishes
// its menu, the values it offers and which are selectable at the moment.
func describeSettings(ctx context.Context, cam *lumix.Client) ([]settingView, error) {
	menu, err := cam.Menu(ctx)
	if errors.Is(err, lumix.ErrUnreachable) {
		return nil, err
	}
	if err != nil {
		menu = nil // older or different firmware: fall back to built-in lists
	}
	var lens *lumix.Lens
	if l, err := cam.Lens(ctx); err == nil {
		lens = l
	}

	var out []settingView
	for _, s := range lumix.Settings {
		v := settingView{Type: s.Type, Label: s.Label, Enabled: true, Source: "built-in", Options: []optionView{}}
		value, value2, err := cam.GetSetting(ctx, s.Type)
		var ce *lumix.Error
		switch {
		case errors.As(err, &ce):
			v.Error = ce.Result
		case err != nil:
			return nil, err
		}

		var ms *lumix.MenuSetting
		if menu != nil {
			ms = menu.Setting(s.Type)
		}
		if ms != nil {
			v.Source, v.Enabled = "camera", ms.Enabled()
			for _, o := range ms.Options {
				if o.Param && o.Value == "" {
					continue // free-form value (e.g. clip length): no list to offer
				}
				ov := optionView{Value: o.Value, Enabled: o.Enabled}
				if !o.Param {
					ov.Value = join2(o.Value, o.Value2)
				}
				switch {
				case s.Decode(o.Value) != o.Value:
					ov.Label = s.Decode(o.Value)
				case o.Title != "":
					ov.Label = o.Title
				default:
					ov.Label = ov.Value
				}
				if o.Param && o.Value == value && value2 == "" {
					value2 = o.Current2 // e.g. the colour temperature in use
				}
				v.Options = append(v.Options, ov)
			}
		} else {
			for _, o := range s.Options {
				v.Options = append(v.Options, optionView{o.Value, o.Label, true})
			}
		}

		// Shutter and aperture are not enumerated by the menu, only switched
		// on and off (by the mode dial); the lens bounds their range.
		if id := map[string]string{"shtrspeed": "menu_item_id_shutter_speed", "focal": "menu_item_id_aperture"}[s.Type]; id != "" && menu != nil {
			if on, known := menu.ItemEnabled(id); known {
				v.Enabled = on
			}
			if lens != nil {
				v.Options = withinLens(s.Type, v.Options, lens)
			}
		}
		if v.Error == "" {
			v.Value = join2(value, value2)
		}
		out = append(out, v)
	}
	return out, nil
}

func withinLens(typ string, opts []optionView, lens *lumix.Lens) []optionView {
	lo, hi := -1<<30, 1<<30
	if typ == "focal" {
		if n, ok := num256(lens.MaxAperture); ok {
			lo = n - 2
		}
		if n, ok := num256(lens.MinAperture); ok && n > 0 {
			hi = n + 2
		}
	} else if n, ok := num256(lens.FastestShutter); ok && n > 0 {
		hi = n + 2
	}
	kept := opts[:0:0]
	if typ == "focal" && lo > 0 {
		// A lens's widest aperture is often off the third-stop grid (f/1.7).
		wide, onGrid := lens.MaxAperture, false
		for _, o := range opts {
			onGrid = onGrid || o.Value == wide
		}
		if !onGrid {
			kept = append(kept, optionView{wide, lumix.DecodeAperture(wide), true})
			lo += 3 // drop grid values that are the same stop to within rounding
		}
	}
	for _, o := range opts {
		if n, ok := num256(o.Value); !ok || (n >= lo && n <= hi) {
			kept = append(kept, o)
		}
	}
	return kept
}
