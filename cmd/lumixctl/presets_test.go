package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
	"github.com/michaelwinser/lumix-gh3-remote/lumix/fakecam"
)

func TestPresetRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMIXCTL_PRESETS", dir)
	fake := fakecam.Start()
	defer fake.Close()
	cam := lumix.New(fake.Host)
	ctx := context.Background()

	// Save what the camera has now.
	cam.SetSetting(ctx, "iso", "800", "")
	if err := presetCommand(ctx, cam, []string{"save", "studio"}); err != nil {
		t.Fatal(err)
	}
	p, err := loadPreset("studio")
	if err != nil {
		t.Fatal(err)
	}
	if p["iso"] != "800" || p["shtrspeed"] != "2048/256" || p["drivemode"] != "burst h" || len(p) != 9 {
		t.Fatalf("saved preset = %v", p)
	}

	// Change the camera, then bring the preset back.
	cam.SetSetting(ctx, "iso", "3200", "")
	cam.SetSetting(ctx, "shtrspeed", "0/256", "")
	if err := presetCommand(ctx, cam, []string{"load", "studio"}); err != nil {
		t.Fatal(err)
	}
	if fake.Setting("iso") != "800" || fake.Setting("shtrspeed") != "2048/256" {
		t.Errorf("after load: iso=%s shutter=%s", fake.Setting("iso"), fake.Setting("shtrspeed"))
	}

	// A subset preset, and a hand-written one with a second parameter.
	if err := presetCommand(ctx, cam, []string{"save", "exposure-only", "shutter", "aperture", "iso"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := loadPreset("exposure-only"); len(p) != 3 || p["focal"] != "1280/256" {
		t.Errorf("subset preset = %v", p)
	}
	os.WriteFile(filepath.Join(dir, "tungsten.json"), []byte(`{"whitebalance": "color_temp 3200"}`), 0o644)
	if err := presetCommand(ctx, cam, []string{"load", "tungsten"}); err != nil {
		t.Fatal(err)
	}
	if fake.Setting("whitebalance") != "color_temp" || fake.Setting("whitebalance.value2") != "3200" {
		t.Error("value2 not applied from preset")
	}

	// A colour temperature the camera only reports through its menu is kept.
	cam.SetSetting(ctx, "whitebalance", "color_temp", "")
	if p, err := readSettings(ctx, cam, nil); err != nil || p["whitebalance"] != "color_temp 3000" {
		t.Errorf("whitebalance = %q, %v", p["whitebalance"], err)
	}

	names, _ := listPresets()
	if strings.Join(names, ",") != "exposure-only,studio,tungsten" {
		t.Errorf("list = %v", names)
	}
	if err := presetCommand(ctx, cam, []string{"delete", "tungsten"}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPreset("tungsten"); err == nil || !strings.Contains(err.Error(), "studio") {
		t.Errorf("missing preset error should list the others: %v", err)
	}
	for _, bad := range []string{"../etc", "a/b", ".hidden", ""} {
		if _, err := presetPath(bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

func TestPresetRefusedSettingsDoNotStopTheRest(t *testing.T) {
	t.Setenv("LUMIXCTL_PRESETS", t.TempDir())
	fake := fakecam.Start()
	defer fake.Close()
	fake.Refuse = "focal"
	cam := lumix.New(fake.Host)

	p := preset{"shtrspeed": "1536/256", "focal": "512/256", "iso": "200"}
	applied, refused, err := p.apply(context.Background(), cam)
	if err != nil || applied != 2 || len(refused) != 1 || !strings.Contains(refused[0], "f/2") {
		t.Fatalf("apply = %d, %v, %v", applied, refused, err)
	}
	if fake.Setting("iso") != "200" {
		t.Error("setting after the refused one was not applied")
	}
}

func TestDescribeSettingsUsesCameraMenu(t *testing.T) {
	fake := fakecam.Start()
	defer fake.Close()
	views, err := describeSettings(context.Background(), lumix.New(fake.Host))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]settingView{}
	for _, v := range views {
		by[v.Type] = v
	}
	if v := by["shtrspeed"]; v.Enabled || v.Value != "2048/256" {
		t.Errorf("shutter should be readable but not changeable: %+v", v.Enabled)
	}
	if v := by["focal"]; !v.Enabled || v.Options[0].Value != "434/256" || v.Options[1].Label != "f/2" || v.Options[len(v.Options)-1].Label != "f/22" {
		t.Errorf("aperture should be limited to the lens: first %v last %v", v.Options[0], v.Options[len(v.Options)-1])
	}
	if v := by["iso"]; v.Source != "camera" || len(v.Options) != 5 || v.Options[2].Enabled {
		t.Errorf("iso = %+v", v)
	}
	if v := by["drivemode"]; v.Value != "burst h" || v.Options[1].Value != "burst h" || v.Options[1].Label != "Burst H" {
		t.Errorf("drivemode = %+v", v)
	}
	if v := by["lightmetering"]; v.Error != "err_param" || v.Source != "built-in" {
		t.Errorf("unreadable setting = %+v", v)
	}
	var out strings.Builder
	if err := probe(context.Background(), lumix.New(fake.Host), &out, true, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "model            GH3") || strings.Contains(out.String(), "VALUE CHANGED") {
		t.Errorf("probe output:\n%s", out.String())
	}
}
