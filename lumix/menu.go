package lumix

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// The camera describes its own remote-control menus. "allmenu" is the full,
// static definition: every setting command the body understands, with titles
// in several languages. "curmenu" is the live view of it: which items can be
// used right now (that depends on the mode dial, lens, focus mode...) and the
// current value of some.

// MenuOption is one value a setting can take.
type MenuOption struct {
	Value   string // cmd_value
	Value2  string // cmd_value2, empty if none
	Title   string // the camera's own English label
	Enabled bool   // selectable in the camera's current state
	// Param is set when Value2 is a free parameter (a colour temperature, a
	// photo style adjustment) rather than a fixed word.
	Param          bool
	Min, Max, Step string // range of the parameter, when the camera states one
	// Current2 is the parameter's current value as reported by curmenu.
	Current2 string
}

// MenuSetting is one setting type with the values the camera offers.
type MenuSetting struct {
	Type    string
	Title   string
	Options []MenuOption
}

// Enabled reports whether any value of the setting can be selected now.
func (s *MenuSetting) Enabled() bool {
	for _, o := range s.Options {
		if o.Enabled {
			return true
		}
	}
	return false
}

// Menu is the camera's menu in its current state.
type Menu struct {
	Model    string
	Settings []MenuSetting
	items    map[string]bool // menu item id -> enabled, from curmenu
}

// Setting returns the menu entry for a setting type, or nil.
func (m *Menu) Setting(typ string) *MenuSetting {
	for i := range m.Settings {
		if m.Settings[i].Type == typ {
			return &m.Settings[i]
		}
	}
	return nil
}

// ItemEnabled reports the state of a raw menu item such as
// "menu_item_id_shutter_speed"; known is false if curmenu does not list it.
func (m *Menu) ItemEnabled(id string) (enabled, known bool) {
	enabled, known = m.items[id]
	return
}

type menuItem struct {
	id, parent, titleID string
	typ, value, value2  string
	min, max, step      string
	isCmd               bool
}

// MenuDef is the parsed, static "allmenu" document.
type MenuDef struct {
	model  string
	items  []menuItem
	titles map[string]string
}

func attrMap(se xml.StartElement) map[string]string {
	m := make(map[string]string, len(se.Attr))
	for _, a := range se.Attr {
		m[a.Name.Local] = a.Value
	}
	return m
}

// ParseAllMenu parses the reply to getinfo allmenu.
func ParseAllMenu(doc string) (*MenuDef, error) {
	def := &MenuDef{titles: map[string]string{}}
	dec := xml.NewDecoder(strings.NewReader(doc))
	dec.Strict = false
	var stack []string // ids of the enclosing <item> elements
	lang, titleID := 0, ""
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("allmenu: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			a := attrMap(t)
			switch t.Name.Local {
			case "menuset":
				def.model = a["model"]
			case "item":
				it := menuItem{id: a["id"], titleID: a["title_id"], min: a["min_val"], max: a["max_val"], step: a["step_val"]}
				if len(stack) > 0 {
					it.parent = stack[len(stack)-1]
				}
				if a["cmd_mode"] == "setsetting" {
					it.isCmd, it.typ, it.value, it.value2 = true, a["cmd_type"], a["cmd_value"], a["cmd_value2"]
				}
				def.items = append(def.items, it)
				stack = append(stack, it.id)
			case "language":
				lang++
			case "title":
				if lang == 1 { // the first language is the default, English
					titleID = a["id"]
				}
			}
		case xml.CharData:
			if titleID != "" {
				def.titles[titleID] += string(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "item":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			case "title":
				titleID = ""
			}
		}
	}
	if len(def.items) == 0 {
		return nil, fmt.Errorf("allmenu: no menu items found")
	}
	return def, nil
}

// Current combines the static definition with a getinfo curmenu reply.
func (def *MenuDef) Current(curmenu string) (*Menu, error) {
	type cur struct {
		enabled bool
		option2 string
	}
	state := map[string]cur{}
	dec := xml.NewDecoder(strings.NewReader(curmenu))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("curmenu: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "item" {
			a := attrMap(se)
			state[a["id"]] = cur{a["enable"] != "no", a["option2"]}
		}
	}

	m := &Menu{Model: def.model, items: map[string]bool{}}
	for id, c := range state {
		m.items[id] = c.enabled
	}
	enabled := func(id string) bool {
		c, ok := state[id]
		return !ok || c.enabled
	}
	index := map[string]int{}
	for _, it := range def.items {
		if !it.isCmd || it.typ == "" {
			continue
		}
		i, ok := index[it.typ]
		if !ok {
			i = len(m.Settings)
			index[it.typ] = i
			title := def.titles["title_"+strings.TrimPrefix(it.parent, "menu_item_id_")]
			m.Settings = append(m.Settings, MenuSetting{Type: it.typ, Title: strings.TrimSpace(title)})
		}
		s := &m.Settings[i]
		opt := MenuOption{
			Value: it.value, Value2: it.value2, Title: strings.TrimSpace(def.titles[it.titleID]),
			// An item is usable when neither it nor the group it sits in is greyed out.
			Enabled: enabled(it.id) && (it.parent == "" || enabled(it.parent)),
			Min:     it.min, Max: it.max, Step: it.step,
			Current2: state[it.id].option2,
		}
		if opt.Value == "__value__" {
			opt.Value, opt.Param = "", true
		}
		if opt.Value2 == "__value__" {
			opt.Value2, opt.Param = "", true
		}
		// The same value can appear twice (picture sizes with and without
		// extra tele conversion); keep one, enabled if either is.
		dup := false
		for j := range s.Options {
			if s.Options[j].Value == opt.Value && s.Options[j].Value2 == opt.Value2 {
				s.Options[j].Enabled = s.Options[j].Enabled || opt.Enabled
				dup = true
			}
		}
		if !dup {
			s.Options = append(s.Options, opt)
		}
	}
	return m, nil
}

// Menu fetches the camera's menu in its current state. The large static part
// is fetched once per client and reused.
func (c *Client) Menu(ctx context.Context) (*Menu, error) {
	c.menuMu.Lock()
	def := c.menuDef
	c.menuMu.Unlock()
	if def == nil {
		doc, err := c.Info(ctx, "allmenu")
		if err != nil {
			return nil, err
		}
		if def, err = ParseAllMenu(doc); err != nil {
			return nil, err
		}
		c.menuMu.Lock()
		c.menuDef = def
		c.menuMu.Unlock()
	}
	doc, err := c.Info(ctx, "curmenu")
	if err != nil {
		return nil, err
	}
	return def.Current(doc)
}

// Lens is the lens information the camera reports.
type Lens struct {
	MinAperture, MaxAperture string // raw values: smallest opening (f/22) and widest (f/1.7)
	FastestShutter           string // raw value
	Raw                      []string
}

// Lens queries the attached lens.
func (c *Client) Lens(ctx context.Context) (*Lens, error) {
	body, err := c.Info(ctx, "lens")
	if err != nil {
		return nil, err
	}
	f := strings.Split(body, ",")[1:]
	l := &Lens{Raw: f}
	if len(f) >= 3 {
		l.MinAperture, l.MaxAperture, l.FastestShutter = f[0], f[1], f[2]
	}
	return l, nil
}
