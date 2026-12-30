// Command lumixctl remote-controls a Panasonic Lumix camera over WiFi:
// shooting, video, focus, zoom, exposure settings and live view, from the
// command line or from a local web page.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
	"github.com/michaelwinser/lumix-gh3-remote/lumix/fakecam"
)

const usage = `lumixctl - remote control for Panasonic Lumix cameras over WiFi

Usage: lumixctl [-host IP] [-preset NAME] [-v] <command> [arguments]

  serve [-addr 127.0.0.1:8080] [-open=false]
                             web remote with live view (the default command)
  demo                       the web remote against a built-in simulated camera
  discover                   find cameras on the local network
  connect                    register with the camera (accept the prompt on its screen)
  state                      battery, mode, card, recording status
  capture [-hold 2s] [-af]   take a picture; -hold keeps the shutter down (burst, bulb)
  record start [-for 30s]    start video; on a GH3 the clip runs for the set clip length
  record stop                stop video (not supported by the GH3)
  af                         one-shot autofocus
  focus tele|wide [-fast] [-n steps]   manual focus steps (tele = far, wide = near)
  zoom tele|wide [-fast] [-for 500ms]  power zoom for a duration
  get [setting ...]          read settings (all known ones when none are named)
  set <setting> <value> [value2]       change a setting
  settings                   list known settings and their values
  preset save <name> [setting ...]     store the camera's current settings (all, or those named)
  preset load <name>         apply a stored preset to the camera
  preset list | show <name> | delete <name>
  mode rec|play              switch between shooting and playback
  clock [YYYYMMDDhhmmss+ZZZZ]  set the camera clock (default: this computer's time)
  info capability|allmenu|curmenu|lens   dump camera information
  snapshot [file.jpg]        save one live view frame
  probe [-write] [-dump DIR] report what this camera supports and what works
  raw key=value ...          send any cam.cgi request, e.g. raw mode=getstate

Settings accept friendly values:  set shutter 1/250   set shutter 2s
  set aperture 5.6   set iso 400   set ev -0.7   set wb color_temp 5500

-preset NAME applies a stored preset before the command runs, e.g.
  lumixctl -preset studio            (web remote, camera set up for the studio)
  lumixctl -preset studio capture

The camera address comes from -host, else $LUMIX_HOST, else ` + lumix.DefaultHost + `.
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "lumixctl:", err)
		os.Exit(1)
	}
}

func run() error {
	host := os.Getenv("LUMIX_HOST")
	if host == "" {
		host = lumix.DefaultHost
	}
	flag.StringVar(&host, "host", host, "camera IP address")
	presetFlag := flag.String("preset", "", "apply this stored preset first")
	verbose := flag.Bool("v", false, "log every camera request")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	cam := lumix.New(host)
	if *verbose {
		cam.Log = func(f string, a ...any) { fmt.Fprintf(os.Stderr, "> "+f+"\n", a...) }
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cmd, args := "serve", flag.Args()
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	need := func(n int, what string) error {
		if fs.NArg() < n {
			return fmt.Errorf("usage: lumixctl %s %s", cmd, what)
		}
		return nil
	}

	if *presetFlag != "" {
		switch cmd {
		case "help", "demo", "discover", "settings", "preset":
			return fmt.Errorf("-preset makes no sense with %q", cmd)
		}
		// Refused settings are reported but do not stop the command.
		if _, err := applyNamed(ctx, cam, *presetFlag); err != nil {
			return err
		}
	}

	switch cmd {
	case "help":
		fmt.Print(usage)
		return nil

	case "serve":
		addr := fs.String("addr", "127.0.0.1:8080", "address for the web page")
		open := fs.Bool("open", true, "open the page in the default browser")
		port := fs.Int("stream-port", lumix.DefaultStreamPort, "local UDP port for live view")
		fs.Parse(args)
		return serve(ctx, cam, *addr, *port, *open)

	case "demo":
		addr := fs.String("addr", "127.0.0.1:8080", "address for the web page")
		open := fs.Bool("open", true, "open the page in the default browser")
		fs.Parse(args)
		fake := fakecam.Start()
		defer fake.Close()
		fake.PromptsBeforeAccept = 1
		cam.Host = fake.Host
		return serve(ctx, cam, *addr, 0, *open)

	case "discover":
		fs.Parse(args)
		found, err := lumix.Discover(ctx, 3*time.Second)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errors.New("no camera answered; check that the camera's WiFi is on and this computer is on the same network")
		}
		for _, f := range found {
			fmt.Printf("%s\t%s\n", f.Host, f.Server)
		}
		return nil

	case "connect":
		fs.Parse(args)
		fmt.Fprintln(os.Stderr, "Asking the camera for access; accept the prompt on its screen if one appears...")
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		model, err := cam.Connect(cctx)
		if err != nil {
			return err
		}
		fmt.Println("connected", model)
		return nil

	case "state":
		fs.Parse(args)
		fields, err := cam.State(ctx)
		if err != nil {
			return err
		}
		for _, f := range fields {
			fmt.Printf("%-24s %s\n", f.Name, f.Value)
		}
		return nil

	case "capture":
		hold := fs.Duration("hold", 0, "keep the shutter pressed this long")
		af := fs.Bool("af", false, "autofocus first")
		fs.Parse(args)
		if *af {
			if err := cam.AutoFocus(ctx); err != nil {
				return err
			}
			time.Sleep(time.Second)
		}
		return cam.Shoot(ctx, *hold)

	case "record":
		sub, rest := "", args
		if len(rest) > 0 {
			sub, rest = rest[0], rest[1:]
		}
		length := fs.Duration("for", 0, "start: clip length; the camera stops by itself after this long")
		fs.Parse(rest)
		switch sub {
		case "start":
			if *length > 0 {
				return cam.RecordFor(ctx, *length)
			}
			return cam.RecordStart(ctx)
		case "stop":
			return cam.RecordStop(ctx)
		}
		return errors.New("usage: lumixctl record start [-for 30s] | stop")

	case "af":
		return cam.AutoFocus(ctx)

	case "focus", "zoom":
		dir, rest := "", args
		if len(rest) > 0 {
			dir, rest = rest[0], rest[1:]
		}
		fast := fs.Bool("fast", false, "move fast")
		steps := fs.Int("n", 1, "focus: number of steps")
		dur := fs.Duration("for", 500*time.Millisecond, "zoom: how long to move")
		fs.Parse(rest)
		if dir != "tele" && dir != "wide" {
			return fmt.Errorf("usage: lumixctl %s tele|wide [-fast] ...", cmd)
		}
		if cmd == "zoom" {
			if err := cam.Zoom(ctx, dir, *fast); err != nil {
				return err
			}
			select {
			case <-time.After(*dur):
			case <-ctx.Done():
			}
			return cam.Zoom(context.WithoutCancel(ctx), "stop", false)
		}
		var pos []string
		for i := 0; i < *steps; i++ {
			if i > 0 {
				time.Sleep(200 * time.Millisecond) // the camera drops steps sent faster than this
			}
			var err error
			if pos, err = cam.Focus(ctx, dir, *fast); err != nil {
				return err
			}
		}
		fmt.Println("focus position:", strings.Join(pos, " / "))
		return nil

	case "get":
		fs.Parse(args)
		p, err := readSettings(ctx, cam, fs.Args())
		if err != nil {
			return err
		}
		for _, typ := range p.order() {
			if d := p.describe(typ); d != p[typ] {
				fmt.Printf("%-14s %s  (%s)\n", typ, d, p[typ])
			} else {
				fmt.Printf("%-14s %s\n", typ, d)
			}
		}
		return nil

	case "set":
		fs.Parse(args)
		if err := need(2, "<setting> <value> [value2]"); err != nil {
			return err
		}
		s := lumix.LookupSetting(fs.Arg(0))
		raw, err := s.Encode(fs.Arg(1))
		if err != nil {
			return err
		}
		value2 := fs.Arg(2)
		if v, v2, ok := strings.Cut(raw, " "); ok && value2 == "" {
			raw, value2 = v, v2
		}
		return cam.SetSetting(ctx, s.Type, raw, value2)

	case "preset":
		return presetCommand(ctx, cam, args)

	case "probe":
		write := fs.Bool("write", false, "also test writing: set each setting to the value it already has")
		dir := fs.String("dump", "", "directory to save the camera's raw replies in")
		fs.Parse(args)
		return probe(ctx, cam, os.Stdout, *write, *dir)

	case "settings":
		for _, s := range lumix.Settings {
			name := s.Type
			if s.Alias != "" {
				name += " (" + s.Alias + ")"
			}
			labels := make([]string, len(s.Options))
			for i, o := range s.Options {
				labels[i] = strings.TrimPrefix(strings.TrimSuffix(o.Label, " EV"), "f/")
			}
			fmt.Printf("%-26s %s\n", name, strings.Join(labels, " "))
		}
		return nil

	case "mode":
		fs.Parse(args)
		switch fs.Arg(0) {
		case "rec":
			return cam.RecMode(ctx)
		case "play":
			return cam.PlayMode(ctx)
		}
		return errors.New("usage: lumixctl mode rec|play")

	case "clock":
		fs.Parse(args)
		if fs.NArg() > 0 {
			return cam.SetSetting(ctx, "clock", fs.Arg(0), "")
		}
		return cam.SetClock(ctx, time.Now())

	case "info":
		fs.Parse(args)
		if err := need(1, "capability|allmenu|curmenu|lens"); err != nil {
			return err
		}
		body, err := cam.Info(ctx, fs.Arg(0))
		if err != nil {
			return err
		}
		fmt.Println(body)
		return nil

	case "snapshot":
		port := fs.Int("stream-port", lumix.DefaultStreamPort, "local UDP port for live view")
		fs.Parse(args)
		file := "liveview.jpg"
		if fs.NArg() > 0 {
			file = fs.Arg(0)
		}
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		st := lumix.NewStream(cam, *port)
		errc := make(chan error, 1)
		go func() { errc <- st.Run(sctx) }()
		frame, _, err := st.Next(sctx, 0)
		if err != nil {
			select {
			case rerr := <-errc:
				if rerr != nil {
					return rerr
				}
			default:
			}
			return fmt.Errorf("no live view frame arrived on UDP port %d (camera not in rec mode, or a firewall is blocking incoming UDP)", *port)
		}
		if err := os.WriteFile(file, frame, 0o644); err != nil {
			return err
		}
		cancel()
		<-errc
		fmt.Println("saved", file, strconv.Itoa(len(frame)), "bytes")
		return nil

	case "raw":
		var params []lumix.P
		for _, a := range args {
			k, v, ok := strings.Cut(a, "=")
			if !ok {
				return fmt.Errorf("raw wants key=value arguments, got %q", a)
			}
			params = append(params, lumix.P{K: k, V: v})
		}
		body, err := cam.Raw(ctx, params...)
		if err != nil {
			return err
		}
		fmt.Println(body)
		return nil
	}
	return fmt.Errorf("unknown command %q; run lumixctl help", cmd)
}
