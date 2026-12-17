package tooling

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Design tokens: design/tokens.json is the one source for the values every app shares
// (docs/specs/cross-platform-desktop.md section 3). The decoder rejects unknown keys, the
// contrast gate rejects unreadable colors, and the generator writes one file per consumer.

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
	Fill       string `json:"fill"`
}

type tokenText struct {
	Positive      tokenPair `json:"positive"`
	Caution       tokenPair `json:"caution"`
	Critical      tokenPair `json:"critical"`
	SecondaryText tokenPair `json:"secondaryText"`
	Link          tokenPair `json:"link"`
}

type designTokens struct {
	Version int                `json:"version"`
	Space   map[string]float64 `json:"space"`
	Radius  map[string]float64 `json:"radius"`
	Layout  struct {
		PanelWidth   float64 `json:"panelWidth"`
		ContentWidth float64 `json:"contentWidth"`
	} `json:"layout"`
	Color struct {
		Text tokenText `json:"text"`
		Fill struct {
			Destructive tokenFill `json:"destructive"`
		} `json:"fill"`
	} `json:"color"`
	Contrast struct {
		Minimum      float64             `json:"minimum"`
		Text         string              `json:"text"`
		Fill         string              `json:"fill"`
		Surfaces     map[string][]string `json:"surfaces"`
		SurfacesNote string              `json:"surfacesNote"`
	} `json:"contrast"`
	Tone   map[string]string `json:"tone"`
	Motion struct {
		DurationMs   int               `json:"durationMs"`
		Easing       [4]float64        `json:"easing"`
		ReduceMotion string            `json:"reduceMotion"`
		Platform     map[string]string `json:"platform"`
	} `json:"motion"`
	Mark struct {
		Coordinates string                  `json:"coordinates"`
		Grid        float64                 `json:"grid"`
		StrokeWidth float64                 `json:"strokeWidth"`
		Layers      []string                `json:"layers"`
		PlateOutl   string                  `json:"plateOutline"`
		PlateSolid  string                  `json:"plateSolid"`
		Dash        [2]float64              `json:"dash"`
		Holes       map[string][][4]float64 `json:"holes"`
		States      map[string]struct {
			Plate  string `json:"plate"`
			Holes  string `json:"holes"`
			Dashed bool   `json:"dashed"`
		} `json:"states"`
		LineCap       string `json:"lineCap"`
		DashedLineCap string `json:"dashedLineCap"`
		LineJoin      string `json:"lineJoin"`
	} `json:"mark"`
	Platform struct {
		Macos   map[string]string `json:"macos"`
		Windows map[string]string `json:"windows"`
		GTK     map[string]string `json:"gtk"`
		Web     struct {
			Light tokenWebColors `json:"light"`
			Dark  tokenWebColors `json:"dark"`
		} `json:"web"`
		HighContrast map[string]string `json:"highContrast"`
	} `json:"platform"`
}

var (
	markToken     = regexp.MustCompile(`[A-Za-z]|-?[0-9]+(?:\.[0-9]+)?`)
	tokenHex      = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	tokenSpaces   = []string{"1", "2", "3", "4", "5"}
	tokenRadii    = []string{"s", "m"}
	tokenTones    = []string{"neutral", "positive", "caution", "critical"}
	tokenStates   = []string{"idle", "running", "paused", "draining", "attention"}
	tokenHoleKeys = []string{"paused", "attention"}
)

// ParseTokens decodes design/tokens.json strictly and checks the contrast rule.
func ParseTokens(data []byte) (*designTokens, error) {
	var t designTokens
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&t); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	if decoder.More() {
		return nil, errors.New("tokens.json: trailing data")
	}
	if err := t.validate(); err != nil {
		return nil, err
	}
	return &t, t.checkContrast()
}

func hasExactKeys[V any](m map[string]V, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := m[key]; !ok {
			return false
		}
	}
	return true
}

func (t *designTokens) validate() error {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if t.Version != 1 {
		fail("version must be 1")
	}
	if !hasExactKeys(t.Space, tokenSpaces) {
		fail("space needs exactly the keys %v", tokenSpaces)
	}
	if !hasExactKeys(t.Radius, tokenRadii) {
		fail("radius needs exactly the keys %v", tokenRadii)
	}
	if !hasExactKeys(t.Tone, tokenTones) {
		fail("tone needs exactly the keys %v", tokenTones)
	}
	for tone, name := range t.Tone {
		if _, ok := t.textColors()[name]; !ok {
			fail("tone %s names unknown text color %q", tone, name)
		}
	}
	for name, pair := range t.textColors() {
		for _, value := range []string{pair.Light, pair.Dark} {
			if !tokenHex.MatchString(value) {
				fail("color.text.%s: %q is not #RRGGBB", name, value)
			}
		}
	}
	fill := t.Color.Fill.Destructive
	for _, value := range []string{fill.Light, fill.Dark, fill.TextOn} {
		if !tokenHex.MatchString(value) {
			fail("color.fill.destructive: %q is not #RRGGBB", value)
		}
	}
	if t.Contrast.Minimum < 1 {
		fail("contrast.minimum must be a ratio of at least 1")
	}
	for _, appearance := range []string{"light", "dark"} {
		if len(t.Contrast.Surfaces[appearance]) == 0 {
			fail("contrast.surfaces.%s is empty", appearance)
		}
		for _, value := range t.Contrast.Surfaces[appearance] {
			if !tokenHex.MatchString(value) {
				fail("contrast.surfaces.%s: %q is not #RRGGBB", appearance, value)
			}
		}
	}
	if len(t.Contrast.Surfaces) != 2 {
		fail("contrast.surfaces needs exactly light and dark")
	}
	if t.Motion.DurationMs <= 0 {
		fail("motion.durationMs must be positive")
	}
	for _, web := range []tokenWebColors{t.Platform.Web.Light, t.Platform.Web.Dark} {
		for _, value := range []string{web.Bg, web.Surface, web.Control, web.Line, web.Edge, web.Text, web.BlueTint, web.RedTint, web.OrangeTint, web.Fill} {
			if !tokenHex.MatchString(value) {
				fail("platform.web: %q is not #RRGGBB", value)
			}
		}
	}
	if t.Mark.Grid <= 0 || t.Mark.StrokeWidth <= 0 || len(t.Mark.Layers) == 0 {
		fail("mark needs a grid, a stroke width and layers")
	}
	for _, data := range append([]string{t.Mark.PlateOutl, t.Mark.PlateSolid}, t.Mark.Layers...) {
		if _, _, err := parseMarkPath(data); err != nil {
			fail("mark path %q: %v", data, err)
		}
	}
	if !hasExactKeys(t.Mark.Holes, tokenHoleKeys) {
		fail("mark.holes needs exactly %v", tokenHoleKeys)
	}
	if !hasExactKeys(t.Mark.States, tokenStates) {
		fail("mark.states needs exactly %v", tokenStates)
	}
	for name, state := range t.Mark.States {
		if state.Plate != "outline" && state.Plate != "solid" {
			fail("mark.states.%s: plate must be outline or solid", name)
		}
		if _, ok := t.Mark.Holes[state.Holes]; state.Holes != "" && !ok {
			fail("mark.states.%s: unknown holes %q", name, state.Holes)
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New("tokens.json is invalid:\n" + strings.Join(problems, "\n"))
	}
	return nil
}

func (t *designTokens) textColors() map[string]tokenPair {
	c := t.Color.Text
	return map[string]tokenPair{"positive": c.Positive, "caution": c.Caution, "critical": c.Critical, "secondaryText": c.SecondaryText, "link": c.Link}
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

// checkContrast applies the rule in contrast: each text color against every surface of its
// appearance, and each fill by its textOn against the fill (WCAG 2 formula).
func (t *designTokens) checkContrast() error {
	var failures []string
	check := func(label, foreground, background string) {
		if ratio := contrastRatio(foreground, background); ratio < t.Contrast.Minimum {
			failures = append(failures, fmt.Sprintf("%s %s on %s is %.2f:1, below %.1f:1", label, foreground, background, ratio, t.Contrast.Minimum))
		}
	}
	for name, pair := range t.textColors() {
		for _, surface := range t.Contrast.Surfaces["light"] {
			check("light "+name, pair.Light, surface)
		}
		for _, surface := range t.Contrast.Surfaces["dark"] {
			check("dark "+name, pair.Dark, surface)
		}
	}
	fill := t.Color.Fill.Destructive
	check("light destructive textOn", fill.TextOn, fill.Light)
	check("dark destructive textOn", fill.TextOn, fill.Dark)
	if len(failures) > 0 {
		sort.Strings(failures)
		return errors.New("tokens.json fails the contrast gate:\n" + strings.Join(failures, "\n"))
	}
	return nil
}

// parseMarkPath reads the absolute M, L and Z commands the mark uses; anything else is rejected.
func parseMarkPath(data string) (points [][2]float64, closed bool, err error) {
	fields := markToken.FindAllString(data, -1)
	if strings.Join(fields, "") != strings.Join(strings.Fields(data), "") {
		return nil, false, errors.New("unexpected characters")
	}
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "M", "L":
			if i+2 >= len(fields) || (fields[i] == "M") != (len(points) == 0) {
				return nil, false, errors.New("expected one M followed by L commands, each with two numbers")
			}
			x, errX := strconv.ParseFloat(fields[i+1], 64)
			y, errY := strconv.ParseFloat(fields[i+2], 64)
			if errX != nil || errY != nil {
				return nil, false, errors.New("coordinates must be numbers")
			}
			points = append(points, [2]float64{x, y})
			i += 2
		case "Z":
			if i != len(fields)-1 {
				return nil, false, errors.New("Z must end the path")
			}
			closed = true
		default:
			return nil, false, fmt.Errorf("unsupported command %q", fields[i])
		}
	}
	if len(points) < 2 {
		return nil, false, errors.New("a path needs at least two points")
	}
	return points, closed, nil
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func rgbParts(hex string) (r, g, b string) {
	return strings.ToUpper(hex[1:3]), strings.ToUpper(hex[3:5]), strings.ToUpper(hex[5:7])
}

// tokenFiles returns every generated file keyed by its repository path.
func (t *designTokens) tokenFiles() map[string][]byte {
	files := map[string][]byte{
		"native/Components/Tokens.generated.swift": []byte(t.swift()),
		"remote/static/tokens.css":                 []byte(t.webCSS()),
		"windows/AgentQueue/Themes/Tokens.xaml":    []byte(t.xaml()),
		"linux/data/tokens.css":                    []byte(t.gtkCSS()),
	}
	for name := range t.Mark.States {
		files["design/mark/"+name+".svg"] = []byte(t.svg(name))
	}
	return files
}

const tokenSource = "design/tokens.json by `go run ./cmd/queue-tool tokens`; edit the source and regenerate"

var tokenTextOrder = []string{"positive", "caution", "critical", "secondaryText", "link"}

func upperFirst(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (t *designTokens) swift() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// Generated from %s. Do not edit.\nimport AppKit\n\nenum Tokens {\n", tokenSource)
	b.WriteString("    static func color(_ hex: UInt32) -> NSColor {\n        NSColor(srgbRed: CGFloat(hex >> 16 & 0xFF) / 255, green: CGFloat(hex >> 8 & 0xFF) / 255, blue: CGFloat(hex & 0xFF) / 255, alpha: 1)\n    }\n\n")
	for _, k := range tokenSpaces {
		fmt.Fprintf(&b, "    static let space%s: CGFloat = %s\n", k, num(t.Space[k]))
	}
	for _, k := range tokenRadii {
		fmt.Fprintf(&b, "    static let radius%s: CGFloat = %s\n", strings.ToUpper(k), num(t.Radius[k]))
	}
	fmt.Fprintf(&b, "    static let panelWidth: CGFloat = %s\n    static let contentWidth: CGFloat = %s\n", num(t.Layout.PanelWidth), num(t.Layout.ContentWidth))
	fmt.Fprintf(&b, "    static let motionDuration: Double = %s\n", num(float64(t.Motion.DurationMs)/1000))
	hex := func(v string) string { return "0x" + strings.ToUpper(v[1:]) }
	pairs := t.textColors()
	for _, name := range tokenTextOrder {
		fmt.Fprintf(&b, "    static let %sLight = color(%s)\n    static let %sDark = color(%s)\n", name, hex(pairs[name].Light), name, hex(pairs[name].Dark))
	}
	fill := t.Color.Fill.Destructive
	fmt.Fprintf(&b, "    static let destructiveFillLight = color(%s)\n    static let destructiveFillDark = color(%s)\n    static let destructiveTextOn = color(%s)\n", hex(fill.Light), hex(fill.Dark), hex(fill.TextOn))
	b.WriteString("\n    /// The queue mark on a 16-unit grid, y down. Open and closed paths are point lists.\n    enum Mark {\n")
	fmt.Fprintf(&b, "        static let grid: CGFloat = %s\n        static let strokeWidth: CGFloat = %s\n        static let dash: [CGFloat] = [%s, %s]\n", num(t.Mark.Grid), num(t.Mark.StrokeWidth), num(t.Mark.Dash[0]), num(t.Mark.Dash[1]))
	points := func(data string) string {
		p, _, _ := parseMarkPath(data)
		parts := make([]string, len(p))
		for i, pt := range p {
			parts[i] = fmt.Sprintf("NSPoint(x: %s, y: %s)", num(pt[0]), num(pt[1]))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	layers := make([]string, len(t.Mark.Layers))
	for i, l := range t.Mark.Layers {
		layers[i] = points(l)
	}
	fmt.Fprintf(&b, "        static let layers: [[NSPoint]] = [%s]\n        static let plateOutline: [NSPoint] = %s\n        static let plateSolid: [NSPoint] = %s\n", strings.Join(layers, ", "), points(t.Mark.PlateOutl), points(t.Mark.PlateSolid))
	for _, key := range tokenHoleKeys {
		rects := make([]string, len(t.Mark.Holes[key]))
		for i, r := range t.Mark.Holes[key] {
			rects[i] = fmt.Sprintf("NSRect(x: %s, y: %s, width: %s, height: %s)", num(r[0]), num(r[1]), num(r[2]), num(r[3]))
		}
		fmt.Fprintf(&b, "        static let %sHoles: [NSRect] = [%s]\n", key, strings.Join(rects, ", "))
	}
	b.WriteString("    }\n}\n")
	return b.String()
}

func (t *designTokens) webCSS() string {
	var b strings.Builder
	fmt.Fprintf(&b, "/* Generated from %s. Do not edit. */\n:root {\n", tokenSource)
	for _, k := range tokenSpaces {
		fmt.Fprintf(&b, "  --space-%s: %spx;\n", k, num(t.Space[k]))
	}
	for _, k := range tokenRadii {
		fmt.Fprintf(&b, "  --radius-%s: %spx;\n", k, num(t.Radius[k]))
	}
	fmt.Fprintf(&b, "  --panel-width: %spx;\n  --content-width: %spx;\n  --motion-duration: %dms;\n  --motion-easing: cubic-bezier(%s, %s, %s, %s);\n",
		num(t.Layout.PanelWidth), num(t.Layout.ContentWidth), t.Motion.DurationMs, num(t.Motion.Easing[0]), num(t.Motion.Easing[1]), num(t.Motion.Easing[2]), num(t.Motion.Easing[3]))
	b.WriteString(t.webColors("  ", t.Platform.Web.Light, func(p tokenPair) string { return p.Light }, t.Color.Fill.Destructive.Light))
	b.WriteString("}\n@media (prefers-color-scheme: dark) {\n  :root {\n")
	b.WriteString(t.webColors("    ", t.Platform.Web.Dark, func(p tokenPair) string { return p.Dark }, t.Color.Fill.Destructive.Dark))
	b.WriteString("  }\n}\n")
	return b.String()
}

func (t *designTokens) webColors(indent string, web tokenWebColors, pick func(tokenPair) string, destructive string) string {
	var b strings.Builder
	pairs := t.textColors()
	for _, item := range [][2]string{{"bg", web.Bg}, {"surface", web.Surface}, {"control", web.Control}, {"line", web.Line}, {"edge", web.Edge}, {"text", web.Text},
		{"secondary", pick(pairs["secondaryText"])}, {"blue", pick(pairs["link"])}, {"blue-tint", web.BlueTint}, {"green", pick(pairs["positive"])}, {"orange", pick(pairs["caution"])},
		{"red", pick(pairs["critical"])}, {"red-tint", web.RedTint}, {"orange-tint", web.OrangeTint}, {"fill", web.Fill}, {"danger-fill", destructive}, {"on-danger-fill", t.Color.Fill.Destructive.TextOn}} {
		fmt.Fprintf(&b, "%s--%s: %s;\n", indent, item[0], strings.ToLower(item[1]))
	}
	return b.String()
}

func (t *designTokens) xaml() string {
	var b strings.Builder
	argb := func(v string) string { return "#FF" + strings.ToUpper(v[1:]) }
	fmt.Fprintf(&b, "<!-- Generated from %s. -->\n", tokenSource)
	b.WriteString("<ResourceDictionary xmlns=\"http://schemas.microsoft.com/winfx/2006/xaml/presentation\" xmlns:x=\"http://schemas.microsoft.com/winfx/2006/xaml\">\n")
	// High contrast: platform contrast colors replace every token color.
	highContrast := map[string]string{"Positive": "SystemColorWindowTextColor", "Caution": "SystemColorWindowTextColor", "Critical": "SystemColorWindowTextColor",
		"SecondaryText": "SystemColorGrayTextColor", "Link": "SystemColorHotlightColor", "DestructiveFill": "SystemColorHighlightColor", "DestructiveTextOn": "SystemColorHighlightTextColor"}
	names := append([]string{}, tokenTextOrder...)
	b.WriteString("  <ResourceDictionary.ThemeDictionaries>\n")
	for _, theme := range []string{"Light", "Dark", "HighContrast"} {
		fmt.Fprintf(&b, "    <ResourceDictionary x:Key=\"%s\">\n", theme)
		emit := func(key, light, dark string) {
			switch theme {
			case "HighContrast":
				fmt.Fprintf(&b, "      <StaticResource x:Key=\"Aq%sColor\" ResourceKey=\"%s\" />\n", key, highContrast[key])
			case "Light":
				fmt.Fprintf(&b, "      <Color x:Key=\"Aq%sColor\">%s</Color>\n", key, argb(light))
			default:
				fmt.Fprintf(&b, "      <Color x:Key=\"Aq%sColor\">%s</Color>\n", key, argb(dark))
			}
		}
		pairs := t.textColors()
		for _, name := range names {
			emit(upperFirst(name), pairs[name].Light, pairs[name].Dark)
		}
		fill := t.Color.Fill.Destructive
		emit("DestructiveFill", fill.Light, fill.Dark)
		emit("DestructiveTextOn", fill.TextOn, fill.TextOn)
		b.WriteString("    </ResourceDictionary>\n")
	}
	b.WriteString("  </ResourceDictionary.ThemeDictionaries>\n")
	for _, k := range tokenSpaces {
		fmt.Fprintf(&b, "  <Thickness x:Key=\"AqSpace%s\">%s</Thickness>\n", k, num(t.Space[k]))
	}
	for _, k := range tokenRadii {
		fmt.Fprintf(&b, "  <CornerRadius x:Key=\"AqRadius%s\">%s</CornerRadius>\n", strings.ToUpper(k), num(t.Radius[k]))
	}
	fmt.Fprintf(&b, "  <x:Double x:Key=\"AqPanelWidth\">%s</x:Double>\n  <x:Double x:Key=\"AqContentWidth\">%s</x:Double>\n", num(t.Layout.PanelWidth), num(t.Layout.ContentWidth))
	fmt.Fprintf(&b, "  <x:Double x:Key=\"AqMotionDurationMs\">%d</x:Double>\n  <x:String x:Key=\"AqMotionKeySpline\">%s,%s,%s,%s</x:String>\n",
		t.Motion.DurationMs, num(t.Motion.Easing[0]), num(t.Motion.Easing[1]), num(t.Motion.Easing[2]), num(t.Motion.Easing[3]))
	for i, layer := range t.Mark.Layers {
		fmt.Fprintf(&b, "  <x:String x:Key=\"AqMarkLayer%d\">%s</x:String>\n", i+1, layer)
	}
	fmt.Fprintf(&b, "  <x:String x:Key=\"AqMarkPlateOutline\">%s</x:String>\n  <x:String x:Key=\"AqMarkPlateSolid\">%s</x:String>\n", t.Mark.PlateOutl, t.Mark.PlateSolid)
	for _, key := range tokenHoleKeys {
		fmt.Fprintf(&b, "  <x:String x:Key=\"AqMark%sHoles\">%s</x:String>\n", upperFirst(key), holesPath(t.Mark.Holes[key]))
	}
	b.WriteString("</ResourceDictionary>\n")
	return b.String()
}

// holesPath draws each hole [x, y, width, height] as a closed rectangle subpath.
func holesPath(holes [][4]float64) string {
	parts := make([]string, len(holes))
	for i, h := range holes {
		parts[i] = fmt.Sprintf("M%s %s h%s v%s h-%s Z", num(h[0]), num(h[1]), num(h[2]), num(h[3]), num(h[2]))
	}
	return strings.Join(parts, " ")
}

func (t *designTokens) gtkCSS() string {
	var b strings.Builder
	fmt.Fprintf(&b, "/* Generated from %s. Load with GtkCssProvider; skip in high contrast. */\n", tokenSource)
	pairs := t.textColors()
	for _, appearance := range []string{"light", "dark"} {
		pick := func(p tokenPair) string {
			if appearance == "light" {
				return p.Light
			}
			return p.Dark
		}
		for _, name := range tokenTextOrder {
			fmt.Fprintf(&b, "@define-color aq_%s_%s %s;\n", name, appearance, strings.ToUpper(pick(pairs[name])))
		}
		fill := t.Color.Fill.Destructive
		fmt.Fprintf(&b, "@define-color aq_destructive_fill_%s %s;\n@define-color aq_destructive_text_on_%s %s;\n", appearance, strings.ToUpper(pick(tokenPair{fill.Light, fill.Dark})), appearance, strings.ToUpper(fill.TextOn))
	}
	return b.String()
}

func (t *designTokens) svg(state string) string {
	s := t.Mark.States[state]
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- Generated from %s. -->\n", tokenSource)
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%s\" height=\"%s\" viewBox=\"0 0 %s %s\">\n", num(t.Mark.Grid), num(t.Mark.Grid), num(t.Mark.Grid), num(t.Mark.Grid))
	stroke := func(d string, cap string, dashed bool) {
		dash := ""
		if dashed {
			dash = fmt.Sprintf(" stroke-dasharray=\"%s %s\"", num(t.Mark.Dash[0]), num(t.Mark.Dash[1]))
		}
		fmt.Fprintf(&b, "  <path d=\"%s\" fill=\"none\" stroke=\"currentColor\" stroke-width=\"%s\" stroke-linecap=\"%s\" stroke-linejoin=\"%s\"%s />\n", d, num(t.Mark.StrokeWidth), cap, t.Mark.LineJoin, dash)
	}
	for _, layer := range t.Mark.Layers {
		stroke(layer, t.Mark.LineCap, false)
	}
	if s.Plate == "outline" {
		cap := t.Mark.LineCap
		if s.Dashed {
			cap = t.Mark.DashedLineCap
		}
		stroke(t.Mark.PlateOutl, cap, s.Dashed)
	} else {
		d := t.Mark.PlateSolid
		if s.Holes != "" {
			d += " " + holesPath(t.Mark.Holes[s.Holes])
		}
		fmt.Fprintf(&b, "  <path d=\"%s\" fill=\"currentColor\" fill-rule=\"evenodd\" />\n", d)
	}
	b.WriteString("</svg>\n")
	return b.String()
}

// Tokens generates every consumer file under root, or with check reports each one that differs
// from the committed copy.
func Tokens(root string, check bool) error {
	data, err := os.ReadFile(filepath.Join(root, "design", "tokens.json"))
	if err != nil {
		return err
	}
	t, err := ParseTokens(data)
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
