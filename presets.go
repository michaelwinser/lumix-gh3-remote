package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
)

// A preset is a JSON file mapping setting types to raw camera values:
//
//	{"shtrspeed": "2048/256", "focal": "1280/256", "iso": "400"}
//
// A value may carry a second parameter after a space, as in
// "whitebalance": "color_temp 5500".
type preset map[string]string

var presetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// presetDir is where presets live: $LUMIXCTL_PRESETS, else the user's config
// directory (~/Library/Application Support/lumixctl/presets on macOS).
func presetDir() (string, error) {
	if d := os.Getenv("LUMIXCTL_PRESETS"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "lumixctl", "presets"), nil
}

func presetPath(name string) (string, error) {
	if !presetName.MatchString(name) {
		return "", fmt.Errorf("bad preset name %q: use letters, digits, dot, dash and underscore", name)
	}
	dir, err := presetDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func listPresets() ([]string, error) {
	dir, err := presetDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	names := []string{}
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".json"); ok && presetName.MatchString(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

func loadPreset(name string) (preset, error) {
	path, err := presetPath(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		have, _ := listPresets()
		if len(have) == 0 {
			return nil, fmt.Errorf("no preset %q; none saved yet (lumixctl preset save %s)", name, name)
		}
		return nil, fmt.Errorf("no preset %q; saved presets: %s", name, strings.Join(have, ", "))
	}
	if err != nil {
		return nil, err
	}
	var p preset
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

func (p preset) write(name string) (string, error) {
	path, err := presetPath(name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	data, _ := json.MarshalIndent(p, "", "  ")
	return path, os.WriteFile(path, append(data, '\n'), 0o644)
}

// readSettings reads the named settings (all known ones when none are named)
// from the camera. Settings the camera will not report are left out, unless
// they were asked for by name.
func readSettings(ctx context.Context, cam *lumix.Client, names []string) (preset, error) {
	views, err := describeSettings(ctx, cam)
	if err != nil {
		return nil, err
	}
	byType := map[string]settingView{}
	for _, v := range views {
		byType[v.Type] = v
	}
	out := preset{}
	if len(names) == 0 {
		for _, v := range views {
			if v.Value != "" {
				out[v.Type] = v.Value
			}
		}
		return out, nil
	}
	for _, n := range names {
		typ := lumix.LookupSetting(n).Type
		if v, ok := byType[typ]; ok {
			if v.Value == "" {
				return nil, &lumix.Error{Result: v.Error, Query: "mode=getsetting&type=" + typ}
			}
			out[typ] = v.Value
			continue
		}
		value, value2, err := cam.GetSetting(ctx, typ)
		if err != nil {
			return nil, err
		}
		out[typ] = join2(value, value2)
	}
	return out, nil
}

// order returns the preset's setting types: known ones in menu order, then
// any others alphabetically.
func (p preset) order() []string {
	var types, rest []string
	known := map[string]bool{}
	for _, s := range lumix.Settings {
		known[s.Type] = true
		if _, ok := p[s.Type]; ok {
			types = append(types, s.Type)
		}
	}
	for t := range p {
		if !known[t] {
			rest = append(rest, t)
		}
	}
	sort.Strings(rest)
	return append(types, rest...)
}

func (p preset) describe(typ string) string {
	value, value2, _ := strings.Cut(p[typ], " ")
	return strings.TrimSpace(lumix.LookupSetting(typ).Decode(value) + " " + value2)
}

// apply sends every setting in the preset to the camera. Settings the camera
// refuses (wrong mode dial position, unsupported value) are returned in
// refused and do not stop the rest; err is for losing the camera altogether.
func (p preset) apply(ctx context.Context, cam *lumix.Client) (applied int, refused []string, err error) {
	for _, typ := range p.order() {
		value, value2, _ := strings.Cut(p[typ], " ")
		if err := cam.SetSetting(ctx, typ, value, value2); err != nil {
			var ce *lumix.Error
			if !errors.As(err, &ce) {
				return applied, refused, err
			}
			refused = append(refused, fmt.Sprintf("%s = %s (%s)", typ, p.describe(typ), ce.Result))
			continue
		}
		applied++
	}
	return applied, refused, nil
}

// applyNamed loads and applies a preset, reporting refusals on stderr.
func applyNamed(ctx context.Context, cam *lumix.Client, name string) (refused int, err error) {
	p, err := loadPreset(name)
	if err != nil {
		return 0, err
	}
	applied, bad, err := p.apply(ctx, cam)
	if err != nil {
		return 0, fmt.Errorf("applying preset %q: %w", name, err)
	}
	fmt.Fprintf(os.Stderr, "preset %q: applied %d of %d settings\n", name, applied, len(p))
	for _, b := range bad {
		fmt.Fprintln(os.Stderr, "  camera refused", b)
	}
	return len(bad), nil
}

func presetCommand(ctx context.Context, cam *lumix.Client, args []string) error {
	const usage = "usage: lumixctl preset list | save <name> [setting ...] | load <name> | show <name> | delete <name>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	sub, name := args[0], ""
	if len(args) > 1 {
		name = args[1]
	}
	if sub != "list" && name == "" {
		return errors.New(usage)
	}
	switch sub {
	case "list":
		names, err := listPresets()
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Println(n)
		}
		if len(names) == 0 {
			fmt.Fprintln(os.Stderr, "no presets saved yet")
		}
		return nil
	case "save":
		if _, err := presetPath(name); err != nil {
			return err
		}
		p, err := readSettings(ctx, cam, args[2:])
		if err != nil {
			return err
		}
		if len(p) == 0 {
			return errors.New("the camera reported no settings; nothing saved")
		}
		path, err := p.write(name)
		if err != nil {
			return err
		}
		fmt.Printf("saved %d settings to %s\n", len(p), path)
		return nil
	case "load", "apply":
		refused, err := applyNamed(ctx, cam, name)
		if err == nil && refused > 0 {
			err = fmt.Errorf("%d settings were refused by the camera", refused)
		}
		return err
	case "show":
		p, err := loadPreset(name)
		if err != nil {
			return err
		}
		for _, typ := range p.order() {
			fmt.Printf("%-14s %s\n", typ, p.describe(typ))
		}
		return nil
	case "delete":
		path, err := presetPath(name)
		if err != nil {
			return err
		}
		if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("no preset %q", name)
		} else if err != nil {
			return err
		}
		fmt.Println("deleted", path)
		return nil
	}
	return errors.New(usage)
}
