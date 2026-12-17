package tooling

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Design tokens: design/tokens.json is the one source for the values every app shares
// (docs/specs/cross-platform-desktop.md section 3). The decoder requires exactly the keys the
// types below name, the contrast gate rejects unreadable colors, and the generator writes one
// file per consumer.

type tokenPair struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

type tokenFill struct {
	Light  string `json:"light"`
	Dark   string `json:"dark"`
	TextOn string `json:"textOn"`
}

type tokenWebColors struct {
	Bg         string `json:"bg"`
	Surface    string `json:"surface"`
	Control    string `json:"control"`
	Line       string `json:"line"`
	Edge       string `json:"edge"`
	Text       string `json:"text"`
	BlueTint   string `json:"blueTint"`
	RedTint    string `json:"redTint"`
	OrangeTint string `json:"orangeTint"`
}

type tokenText struct {
	Positive      tokenPair `json:"positive"`
	Caution       tokenPair `json:"caution"`
	Critical      tokenPair `json:"critical"`
	SecondaryText tokenPair `json:"secondaryText"`
	Link          tokenPair `json:"link"`
}

// tokenState is one mark state. Holes and dashed are optional and apply to a solid and an outlined plate respectively.
type tokenState struct {
	Plate  string `json:"plate"`
	Holes  string `json:"holes,omitempty"`
	Dashed bool   `json:"dashed,omitempty"`
}

type designTokens struct {
	Version int `json:"version"`
	Space   struct {
		S1 float64 `json:"1"`
		S2 float64 `json:"2"`
		S3 float64 `json:"3"`
		S4 float64 `json:"4"`
		S5 float64 `json:"5"`
	} `json:"space"`
	Radius struct {
		S float64 `json:"s"`
		M float64 `json:"m"`
	} `json:"radius"`
	Layout struct {
		PanelWidth   float64 `json:"panelWidth"`
		ContentWidth float64 `json:"contentWidth"`
	} `json:"layout"`
	Color struct {
		Text tokenText `json:"text"`
		Fill struct {
			Primary     tokenFill `json:"primary"`
			Destructive tokenFill `json:"destructive"`
		} `json:"fill"`
	} `json:"color"`
	Contrast struct {
		Minimum  float64 `json:"minimum"`
		Text     string  `json:"text"`
		Fill     string  `json:"fill"`
		Tints    string  `json:"tints"`
		Surfaces struct {
			Light []string `json:"light"`
			Dark  []string `json:"dark"`
		} `json:"surfaces"`
		SurfacesNote string `json:"surfacesNote"`
	} `json:"contrast"`
	Tone struct {
		Neutral  string `json:"neutral"`
		Positive string `json:"positive"`
		Caution  string `json:"caution"`
		Critical string `json:"critical"`
	} `json:"tone"`
	Motion struct {
		DurationMs   int       `json:"durationMs"`
		Easing       []float64 `json:"easing"`
		ReduceMotion string    `json:"reduceMotion"`
		Platform     struct {
			Macos   string `json:"macos"`
			Windows string `json:"windows"`
			GTK     string `json:"gtk"`
			Web     string `json:"web"`
		} `json:"platform"`
	} `json:"motion"`
	Mark struct {
		Coordinates  string    `json:"coordinates"`
		Grid         float64   `json:"grid"`
		StrokeWidth  float64   `json:"strokeWidth"`
		Layers       []string  `json:"layers"`
		PlateOutline string    `json:"plateOutline"`
		PlateSolid   string    `json:"plateSolid"`
		Dash         []float64 `json:"dash"`
		Holes        struct {
			Paused    [][]float64 `json:"paused"`
			Attention [][]float64 `json:"attention"`
		} `json:"holes"`
		States struct {
			Idle      tokenState `json:"idle"`
			Running   tokenState `json:"running"`
			Paused    tokenState `json:"paused"`
			Draining  tokenState `json:"draining"`
			Attention tokenState `json:"attention"`
		} `json:"states"`
		LineCap       string `json:"lineCap"`
		DashedLineCap string `json:"dashedLineCap"`
		LineJoin      string `json:"lineJoin"`
	} `json:"mark"`
	Platform struct {
		Macos struct {
			Surfaces string `json:"surfaces"`
			Accent   string `json:"accent"`
		} `json:"macos"`
		Windows struct {
			Backdrop string `json:"backdrop"`
			Surfaces string `json:"surfaces"`
			Accent   string `json:"accent"`
		} `json:"windows"`
		GTK struct {
			Surfaces string `json:"surfaces"`
			Accent   string `json:"accent"`
		} `json:"gtk"`
		Web struct {
			Light tokenWebColors `json:"light"`
			Dark  tokenWebColors `json:"dark"`
		} `json:"web"`
		HighContrast struct {
			Windows string `json:"windows"`
			GTK     string `json:"gtk"`
			Macos   string `json:"macos"`
		} `json:"highContrast"`
	} `json:"platform"`
}

type namedValue struct {
	Name  string
	Value float64
}

type namedState struct {
	Name string
	tokenState
}

var (
	markToken  = regexp.MustCompile(`[A-Za-z]|-?[0-9]+(?:\.[0-9]+)?`)
	tokenHex   = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	capStyles  = []string{"butt", "round", "square"}
	joinStyles = []string{"miter", "round", "bevel"}
)

func (t *designTokens) spaces() []namedValue {
	s := t.Space
	return []namedValue{{"1", s.S1}, {"2", s.S2}, {"3", s.S3}, {"4", s.S4}, {"5", s.S5}}
}

func (t *designTokens) radii() []namedValue {
	return []namedValue{{"s", t.Radius.S}, {"m", t.Radius.M}}
}

func (t *designTokens) states() []namedState {
	s := t.Mark.States
	return []namedState{{"idle", s.Idle}, {"running", s.Running}, {"paused", s.Paused}, {"draining", s.Draining}, {"attention", s.Attention}}
}

func (t *designTokens) holes(name string) [][]float64 {
	switch name {
	case "paused":
		return t.Mark.Holes.Paused
	case "attention":
		return t.Mark.Holes.Attention
	}
	return nil
}

// textColors lists the text colors in a fixed order.
func (t *designTokens) textColors() []struct {
	Name string
	tokenPair
} {
	c := t.Color.Text
	return []struct {
		Name string
		tokenPair
	}{{"positive", c.Positive}, {"caution", c.Caution}, {"critical", c.Critical}, {"secondaryText", c.SecondaryText}, {"link", c.Link}}
}

func (t *designTokens) textColor(name string) (tokenPair, bool) {
	for _, c := range t.textColors() {
		if c.Name == name {
			return c.tokenPair, true
		}
	}
	return tokenPair{}, false
}

// checkShape requires raw (decoded JSON) to hold exactly the keys, array and scalar types of typ:
// every field present, no extra key, no case-mismatched key. Fields tagged omitempty are optional.
func checkShape(raw any, typ reflect.Type, path string) []string {
	bad := func(want string) []string { return []string{fmt.Sprintf("%s: expected %s", path, want)} }
	switch typ.Kind() {
	case reflect.Struct:
		object, ok := raw.(map[string]any)
		if !ok {
			return bad("an object")
		}
		var problems []string
		known := map[string]bool{}
		for i := 0; i < typ.NumField(); i++ {
			name, options, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if known[name] {
				continue
			}
			known[name] = true
			value, present := object[name]
			switch {
			case present:
				problems = append(problems, checkShape(value, typ.Field(i).Type, path+"."+name)...)
			case options != "omitempty":
				problems = append(problems, fmt.Sprintf("%s.%s is missing", path, name))
			}
		}
		for key := range object {
			if !known[key] {
				problems = append(problems, fmt.Sprintf("%s.%s is not a known key", path, key))
			}
		}
		return problems
	case reflect.Slice:
		array, ok := raw.([]any)
		if !ok {
			return bad("an array")
		}
		var problems []string
		for i, item := range array {
			problems = append(problems, checkShape(item, typ.Elem(), fmt.Sprintf("%s[%d]", path, i))...)
		}
		return problems
	case reflect.String:
		if _, ok := raw.(string); !ok {
			return bad("a string")
		}
	case reflect.Bool:
		if _, ok := raw.(bool); !ok {
			return bad("a boolean")
		}
	case reflect.Float64:
		if _, ok := raw.(float64); !ok {
			return bad("a number")
		}
	case reflect.Int:
		if number, ok := raw.(float64); !ok || number != math.Trunc(number) {
			return bad("an integer")
		}
	}
	return nil
}

// parseTokens decodes design/tokens.json strictly, validates every value and applies the contrast gate.
func parseTokens(data []byte) (*designTokens, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var raw any
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	if decoder.More() {
		return nil, errors.New("tokens.json: trailing data")
	}
	var t designTokens
	if problems := checkShape(raw, reflect.TypeOf(t), "tokens"); len(problems) > 0 {
		sort.Strings(problems)
		return nil, errors.New("tokens.json has the wrong shape:\n" + strings.Join(problems, "\n"))
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	if err := t.validate(); err != nil {
		return nil, err
	}
	if err := t.checkContrast(); err != nil {
		return nil, err
	}
	return &t, nil
}

func (t *designTokens) validate() error {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	positive := func(label string, v float64) {
		if !(v > 0) || math.IsInf(v, 0) {
			fail("%s must be a positive number", label)
		}
	}
	hex := func(label string, values ...string) {
		for _, value := range values {
			if !tokenHex.MatchString(value) {
				fail("%s: %q is not #RRGGBB", label, value)
			}
		}
	}
	oneOf := func(label, value string, allowed []string) {
		if !slices.Contains(allowed, value) {
			fail("%s: %q is not one of %v", label, value, allowed)
		}
	}
	if t.Version != 1 {
		fail("version must be 1")
	}
	for _, v := range append(t.spaces(), t.radii()...) {
		positive("space and radius "+v.Name, v.Value)
	}
	positive("layout.panelWidth", t.Layout.PanelWidth)
	positive("layout.contentWidth", t.Layout.ContentWidth)
	for _, c := range t.textColors() {
		hex("color.text."+c.Name, c.Light, c.Dark)
	}
	for name, fill := range map[string]tokenFill{"primary": t.Color.Fill.Primary, "destructive": t.Color.Fill.Destructive} {
		hex("color.fill."+name, fill.Light, fill.Dark, fill.TextOn)
	}
	for _, tone := range [][2]string{{"neutral", t.Tone.Neutral}, {"positive", t.Tone.Positive}, {"caution", t.Tone.Caution}, {"critical", t.Tone.Critical}} {
		if _, ok := t.textColor(tone[1]); !ok {
			fail("tone %s names unknown text color %q", tone[0], tone[1])
		}
	}
	if !(t.Contrast.Minimum >= 1) {
		fail("contrast.minimum must be a ratio of at least 1")
	}
	for name, surfaces := range map[string][]string{"light": t.Contrast.Surfaces.Light, "dark": t.Contrast.Surfaces.Dark} {
		if len(surfaces) == 0 {
			fail("contrast.surfaces.%s is empty", name)
		}
		hex("contrast.surfaces."+name, surfaces...)
	}
	for name, web := range map[string]tokenWebColors{"light": t.Platform.Web.Light, "dark": t.Platform.Web.Dark} {
		hex("platform.web."+name, web.Bg, web.Surface, web.Control, web.Line, web.Edge, web.Text, web.BlueTint, web.RedTint, web.OrangeTint)
	}
	positive("motion.durationMs", float64(t.Motion.DurationMs))
	if len(t.Motion.Easing) != 4 {
		fail("motion.easing needs four numbers")
	} else if e := t.Motion.Easing; e[0] < 0 || e[0] > 1 || e[2] < 0 || e[2] > 1 {
		fail("motion.easing x values must be within 0 and 1")
	}
	positive("mark.grid", t.Mark.Grid)
	positive("mark.strokeWidth", t.Mark.StrokeWidth)
	if len(t.Mark.Dash) != 2 {
		fail("mark.dash needs two numbers")
	} else {
		positive("mark.dash on length", t.Mark.Dash[0])
		positive("mark.dash off length", t.Mark.Dash[1])
	}
	oneOf("mark.lineCap", t.Mark.LineCap, capStyles)
	oneOf("mark.dashedLineCap", t.Mark.DashedLineCap, capStyles)
	oneOf("mark.lineJoin", t.Mark.LineJoin, joinStyles)
	if len(t.Mark.Layers) == 0 {
		fail("mark.layers is empty")
	}
	for _, data := range append([]string{t.Mark.PlateOutline, t.Mark.PlateSolid}, t.Mark.Layers...) {
		if _, err := parseMarkPath(data); err != nil {
			fail("mark path %q: %v", data, err)
		}
	}
	for _, name := range []string{"paused", "attention"} {
		for i, hole := range t.holes(name) {
			if len(hole) != 4 {
				fail("mark.holes.%s[%d] needs [x, y, width, height]", name, i)
				continue
			}
			positive(fmt.Sprintf("mark.holes.%s[%d] width", name, i), hole[2])
			positive(fmt.Sprintf("mark.holes.%s[%d] height", name, i), hole[3])
		}
	}
	for _, state := range t.states() {
		label := "mark.states." + state.Name
		oneOf(label+".plate", state.Plate, []string{"outline", "solid"})
		if state.Holes != "" {
			oneOf(label+".holes", state.Holes, []string{"paused", "attention"})
		}
		if state.Plate == "solid" && state.Dashed {
			fail("%s: a solid plate cannot be dashed", label)
		}
		if state.Plate == "outline" && state.Holes != "" {
			fail("%s: an outlined plate has no holes", label)
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New("tokens.json is invalid:\n" + strings.Join(problems, "\n"))
	}
	return nil
}

func hexRGB(hex string) [3]float64 {
	var rgb [3]float64
	for i := range rgb {
		v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		rgb[i] = float64(v)
	}
	return rgb
}

func luminance(hex string) float64 {
	rgb := hexRGB(hex)
	for i, v := range rgb {
		v /= 255
		if v <= 0.03928 {
			rgb[i] = v / 12.92
		} else {
			rgb[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*rgb[0] + 0.7152*rgb[1] + 0.0722*rgb[2]
}

func contrastRatio(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// checkContrast applies the rule in contrast (WCAG 2 formula): each text color against every
// surface of its appearance, each text color on the tint it sits on, and each fill by its textOn.
func (t *designTokens) checkContrast() error {
	var failures []string
	check := func(label, foreground, background string) {
		if ratio := contrastRatio(foreground, background); ratio < t.Contrast.Minimum {
			failures = append(failures, fmt.Sprintf("%s %s on %s is %.2f:1, below %.1f:1", label, foreground, background, ratio, t.Contrast.Minimum))
		}
	}
	for _, c := range t.textColors() {
		for _, surface := range t.Contrast.Surfaces.Light {
			check("light "+c.Name, c.Light, surface)
		}
		for _, surface := range t.Contrast.Surfaces.Dark {
			check("dark "+c.Name, c.Dark, surface)
		}
	}
	link, _ := t.textColor("link")
	critical, _ := t.textColor("critical")
	caution, _ := t.textColor("caution")
	light, dark := t.Platform.Web.Light, t.Platform.Web.Dark
	check("light link on blueTint", link.Light, light.BlueTint)
	check("dark link on blueTint", link.Dark, dark.BlueTint)
	check("light critical on redTint", critical.Light, light.RedTint)
	check("dark critical on redTint", critical.Dark, dark.RedTint)
	check("light caution on orangeTint", caution.Light, light.OrangeTint)
	check("dark caution on orangeTint", caution.Dark, dark.OrangeTint)
	for name, fill := range map[string]tokenFill{"primary": t.Color.Fill.Primary, "destructive": t.Color.Fill.Destructive} {
		check("light "+name+" textOn", fill.TextOn, fill.Light)
		check("dark "+name+" textOn", fill.TextOn, fill.Dark)
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		return errors.New("tokens.json fails the contrast gate:\n" + strings.Join(failures, "\n"))
	}
	return nil
}

// parseMarkPath reads the absolute M, L and Z commands the mark uses; anything else is rejected.
func parseMarkPath(data string) (path markPath, err error) {
	fields := markToken.FindAllString(data, -1)
	if strings.Join(fields, "") != strings.Join(strings.Fields(data), "") {
		return path, errors.New("unexpected characters")
	}
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "M", "L":
			if i+2 >= len(fields) || (fields[i] == "M") != (len(path.points) == 0) {
				return markPath{}, errors.New("expected one M followed by L commands, each with two numbers")
			}
			x, errX := strconv.ParseFloat(fields[i+1], 64)
			y, errY := strconv.ParseFloat(fields[i+2], 64)
			if errX != nil || errY != nil {
				return markPath{}, errors.New("coordinates must be numbers")
			}
			path.points = append(path.points, point{x, y})
			i += 2
		case "Z":
			if i != len(fields)-1 {
				return markPath{}, errors.New("Z must end the path")
			}
			path.closed = true
		default:
			return markPath{}, fmt.Errorf("unsupported command %q", fields[i])
		}
	}
	if len(path.points) < 2 {
		return markPath{}, errors.New("a path needs at least two points")
	}
	return path, nil
}

// Tokens generates every consumer file under root, or with check reports each one that differs
// from the committed copy, including generated mark SVGs for states that no longer exist.
func Tokens(root string, check bool) error {
	data, err := os.ReadFile(filepath.Join(root, "design", "tokens.json"))
	if err != nil {
		return err
	}
	t, err := parseTokens(data)
	if err != nil {
		return err
	}
	files := t.tokenFiles()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var stale []string
	markDir := filepath.Join(root, "design", "mark")
	if entries, err := os.ReadDir(markDir); err == nil {
		for _, entry := range entries {
			name := "design/mark/" + entry.Name()
			if _, ok := files[name]; ok || filepath.Ext(name) != ".svg" {
				continue
			}
			if !check {
				if err := os.Remove(filepath.Join(markDir, entry.Name())); err != nil {
					return err
				}
				continue
			}
			stale = append(stale, name)
		}
	}
	for _, name := range names {
		path := filepath.Join(root, filepath.FromSlash(name))
		if check {
			if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, files[name]) {
				stale = append(stale, name)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, files[name], 0o644); err != nil {
			return err
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("generated design token files are stale; run `go run ./cmd/queue-tool tokens`:\n%s", strings.Join(stale, "\n"))
	}
	return nil
}
