package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
)

// probe questions the camera and reports what it supports. Without write it
// only reads. With write it also sets each changeable setting to the value it
// already has, which shows whether the camera accepts our writes without
// changing anything.
func probe(ctx context.Context, cam *lumix.Client, w io.Writer, write bool, dumpDir string) error {
	dump := func(name, body string) {
		if dumpDir == "" {
			return
		}
		os.MkdirAll(dumpDir, 0o755)
		os.WriteFile(filepath.Join(dumpDir, name), []byte(body+"\n"), 0o644)
	}
	section := func(title string) { fmt.Fprintf(w, "\n== %s\n", title) }
	result := func(err error) string {
		var ce *lumix.Error
		switch {
		case err == nil:
			return "ok"
		case errors.As(err, &ce):
			return ce.Result
		}
		return err.Error()
	}

	// Reachability and timing.
	start := time.Now()
	stateDoc, err := cam.Do(ctx, lumix.P{K: "mode", V: "getstate"})
	if err != nil {
		return err
	}
	dump("getstate.xml", stateDoc)
	fmt.Fprintf(w, "camera %s answered in %s\n", cam.Host, time.Since(start).Round(time.Millisecond))

	section("Identity")
	capDoc, err := cam.Info(ctx, "capability")
	dump("capability.xml", capDoc)
	if m := regexp.MustCompile(`<modelname>([^<]*)</modelname>`).FindStringSubmatch(capDoc); m != nil {
		fmt.Fprintln(w, "model           ", m[1])
	} else {
		fmt.Fprintln(w, "capability      ", result(err))
	}
	acc, _ := cam.Raw(ctx, lumix.P{K: "mode", V: "accctrl"}, lumix.P{K: "type", V: "req_acc"}, lumix.P{K: "value", V: "0"}, lumix.P{K: "value2", V: cam.Name})
	fmt.Fprintln(w, "access control  ", lumix.Result(acc), accNote(lumix.Result(acc)))

	section("State")
	fields, err := cam.State(ctx)
	if err != nil {
		fmt.Fprintln(w, result(err))
	}
	for _, f := range fields {
		fmt.Fprintf(w, "%-24s %s\n", f.Name, f.Value)
	}

	section("Lens")
	if lens, err := cam.Lens(ctx); err != nil {
		fmt.Fprintln(w, result(err))
	} else {
		ap, sh := lumix.LookupSetting("focal"), lumix.LookupSetting("shtrspeed")
		fmt.Fprintf(w, "aperture range   %s to %s\nfastest shutter  %s\nraw              %s\n",
			ap.Decode(lens.MaxAperture), ap.Decode(lens.MinAperture), sh.Decode(lens.FastestShutter), strings.Join(lens.Raw, ","))
	}

	section("Commands the camera advertises")
	cmds := regexp.MustCompile(`<camcmd>([^<]*)</camcmd>`).FindAllStringSubmatch(capDoc, -1)
	names := make([]string, len(cmds))
	for i, c := range cmds {
		names[i] = c[1]
	}
	fmt.Fprintln(w, strings.Join(names, " "))
	fmt.Fprintln(w, "(this list is known to be incomplete: video_recstart, for one, works without being listed)")

	section("Menu")
	for _, doc := range []string{"allmenu", "curmenu"} {
		body, err := cam.Info(ctx, doc)
		dump(doc+".xml", body)
		fmt.Fprintf(w, "%-16s %s, %d bytes\n", doc, result(err), len(body))
	}
	menu, menuErr := cam.Menu(ctx)
	if menuErr != nil {
		fmt.Fprintln(w, "menu not usable:", menuErr)
	}

	section("Settings")
	views, err := describeSettings(ctx, cam)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%-14s %-22s %-10s %-9s %s\n", "setting", "current", "changeable", "options", "selectable now")
	shown := map[string]bool{}
	for _, v := range views {
		shown[v.Type] = true
		cur := preset{v.Type: v.Value}.describe(v.Type)
		if v.Error != "" {
			cur = "unreadable: " + v.Error
		}
		var on []string
		for _, o := range v.Options {
			if o.Enabled {
				on = append(on, o.Label)
			}
		}
		list := strings.Join(on, ", ")
		if len(on) == len(v.Options) && len(on) > 12 {
			list = fmt.Sprintf("all %d (%s ... %s)", len(on), on[0], on[len(on)-1])
		}
		fmt.Fprintf(w, "%-14s %-22s %-10v %-9s %s\n", v.Type, cur, yesNo(v.Enabled), v.Source, list)
	}
	if menu != nil {
		var extra []string
		for _, ms := range menu.Settings {
			if !shown[ms.Type] {
				extra = append(extra, fmt.Sprintf("%s (%d values)", ms.Type, len(ms.Options)))
			}
		}
		if len(extra) > 0 {
			fmt.Fprintln(w, "\nin the camera's menu but not shown by lumixctl:", strings.Join(extra, ", "))
		}
	}

	section("Other readable values")
	for _, typ := range []string{"clock", "device_name", "mf_asst", "mf_asst_mag", "ex_tele_conv", "selftimer", "sceneguide", "creativectrl", "peaking", "touch_type"} {
		v, v2, err := cam.GetSetting(ctx, typ)
		if err != nil {
			fmt.Fprintf(w, "%-14s %s\n", typ, result(err))
		} else {
			fmt.Fprintf(w, "%-14s %s\n", typ, join2(v, v2))
		}
	}

	if !write {
		fmt.Fprintln(w, "\nRead-only probe. Add -write to also test setting each value to what it already is.")
		return nil
	}
	section("Write test (each setting set to its current value)")
	for _, v := range views {
		if v.Value == "" {
			continue
		}
		value, value2, _ := strings.Cut(v.Value, " ")
		werr := cam.SetSetting(ctx, v.Type, value, value2)
		after, after2, rerr := cam.GetSetting(ctx, v.Type)
		note := ""
		switch {
		case werr == nil && rerr == nil && join2(after, after2) != v.Value:
			note = "  VALUE CHANGED to " + join2(after, after2)
		case werr != nil && !v.Enabled:
			note = "  (expected: the camera marks it not changeable now)"
		case werr == nil && !v.Enabled:
			note = "  (accepted although the menu marks it not changeable)"
		}
		fmt.Fprintf(w, "%-14s %-22s %s%s\n", v.Type, v.Value, result(werr), note)
	}
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func accNote(r string) string {
	switch {
	case r == "ok":
		return "(accepted)"
	case r == "err_non_support":
		return "(not used in this connection mode; commands work without it)"
	case strings.HasPrefix(r, "ok_under_research"):
		return "(waiting for confirmation on the camera)"
	}
	return ""
}
