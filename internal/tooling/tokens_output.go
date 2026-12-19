package tooling

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const tokenHeader = "Generated from design/tokens.json by `go run ./cmd/queue-tool tokens`. Do not edit."

type point [2]float64

type markPath struct {
	points []point
	closed bool
}

// tokenFiles returns every generated file keyed by its repository path.
func (t *designTokens) tokenFiles() map[string][]byte {
	files := map[string][]byte{
		"native/Components/Tokens.generated.swift":         []byte(t.swift()),
		"remote/static/tokens.css":                         []byte(t.webCSS()),
		"windows/AgentQueue/Themes/Tokens.xaml":            []byte(t.xaml()),
		"windows/AgentQueue/Themes/DestructiveButton.xaml": []byte(t.destructiveButtonXAML()),
		"linux/data/tokens.css":                            []byte(t.gtkCSS()),
		"windows/AgentQueue/Assets/AgentQueue.ico":         t.appIcon(),
	}
	for _, state := range t.states() {
		files["design/mark/"+state.Name+".svg"] = []byte(t.svg(state))
	}
	return files
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func upperFirst(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// snake turns a camelCase token name into snake case.
func snake(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (t *designTokens) swift() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s\nimport AppKit\n\nenum Tokens {\n", tokenHeader)
	b.WriteString("    static func color(_ hex: UInt32) -> NSColor {\n        NSColor(srgbRed: CGFloat(hex >> 16 & 0xFF) / 255, green: CGFloat(hex >> 8 & 0xFF) / 255, blue: CGFloat(hex & 0xFF) / 255, alpha: 1)\n    }\n\n")
	for _, v := range t.spaces() {
		fmt.Fprintf(&b, "    static let space%s: CGFloat = %s\n", v.Name, num(v.Value))
	}
	for _, v := range t.radii() {
		fmt.Fprintf(&b, "    static let radius%s: CGFloat = %s\n", strings.ToUpper(v.Name), num(v.Value))
	}
	fmt.Fprintf(&b, "    static let panelWidth: CGFloat = %s\n    static let contentWidth: CGFloat = %s\n", num(t.Layout.PanelWidth), num(t.Layout.ContentWidth))
	fmt.Fprintf(&b, "    static let motionDuration: Double = %s\n", num(float64(t.Motion.DurationMs)/1000))
	hex := func(v string) string { return "0x" + strings.ToUpper(v[1:]) }
	for _, c := range t.textColors() {
		fmt.Fprintf(&b, "    static let %sLight = color(%s)\n    static let %sDark = color(%s)\n", c.Name, hex(c.Light), c.Name, hex(c.Dark))
	}
	for _, fill := range []struct {
		Name string
		tokenFill
	}{{"primary", t.Color.Fill.Primary}, {"destructive", t.Color.Fill.Destructive}} {
		fmt.Fprintf(&b, "    static let %sFillLight = color(%s)\n    static let %sFillDark = color(%s)\n    static let %sTextOn = color(%s)\n",
			fill.Name, hex(fill.Light), fill.Name, hex(fill.Dark), fill.Name, hex(fill.TextOn))
	}
	m := t.Mark
	b.WriteString("\n    /// The queue mark on a 16-unit grid, y down. Open and closed paths are point lists.\n    enum Mark {\n")
	b.WriteString("        enum Plate: Sendable { case outline, solid }\n        struct State: Sendable {\n            let plate: Plate\n            let dashed: Bool\n            let holes: [NSRect]\n        }\n\n")
	fmt.Fprintf(&b, "        static let grid: CGFloat = %s\n        static let strokeWidth: CGFloat = %s\n        static let dash: [CGFloat] = [%s, %s]\n", num(m.Grid), num(m.StrokeWidth), num(m.Dash[0]), num(m.Dash[1]))
	fmt.Fprintf(&b, "        static let lineCap = NSBezierPath.LineCapStyle.%s\n        static let dashedLineCap = NSBezierPath.LineCapStyle.%s\n        static let lineJoin = NSBezierPath.LineJoinStyle.%s\n        static let miterLimit: CGFloat = %s\n", m.LineCap, m.DashedLineCap, m.LineJoin, num(m.MiterLimit))
	points := func(data string) string {
		p, _ := parseMarkPath(data)
		parts := make([]string, len(p.points))
		for i, pt := range p.points {
			parts[i] = fmt.Sprintf("NSPoint(x: %s, y: %s)", num(pt[0]), num(pt[1]))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	layers := make([]string, len(m.Layers))
	for i, l := range m.Layers {
		layers[i] = points(l)
	}
	fmt.Fprintf(&b, "        static let layers: [[NSPoint]] = [%s]\n        static let plateOutline: [NSPoint] = %s\n        static let plateSolid: [NSPoint] = %s\n", strings.Join(layers, ", "), points(m.PlateOutline), points(m.PlateSolid))
	for _, key := range []string{"paused", "attention"} {
		rects := make([]string, len(t.holes(key)))
		for i, r := range t.holes(key) {
			rects[i] = fmt.Sprintf("NSRect(x: %s, y: %s, width: %s, height: %s)", num(r[0]), num(r[1]), num(r[2]), num(r[3]))
		}
		fmt.Fprintf(&b, "        static let %sHoles: [NSRect] = [%s]\n", key, strings.Join(rects, ", "))
	}
	b.WriteString("\n        /// A mark state; the generator defines the state set, so every switch over it must handle each case.\n        enum Kind: String, Sendable, CaseIterable {\n")
	for _, s := range t.states() {
		fmt.Fprintf(&b, "            case %s\n", s.Name)
	}
	b.WriteString("\n            var state: State {\n                switch self {\n")
	for _, s := range t.states() {
		holes := "[]"
		if s.Holes != "" {
			holes = "Mark." + s.Holes + "Holes"
		}
		fmt.Fprintf(&b, "                case .%s: State(plate: .%s, dashed: %t, holes: %s)\n", s.Name, s.Plate, s.Dashed, holes)
	}
	b.WriteString("                }\n            }\n        }\n    }\n}\n")
	return b.String()
}

func (t *designTokens) webCSS() string {
	var b strings.Builder
	fmt.Fprintf(&b, "/* %s */\n:root {\n", tokenHeader)
	for _, v := range t.spaces() {
		fmt.Fprintf(&b, "  --space-%s: %spx;\n", v.Name, num(v.Value))
	}
	for _, v := range t.radii() {
		fmt.Fprintf(&b, "  --radius-%s: %spx;\n", v.Name, num(v.Value))
	}
	e := t.Motion.Easing
	fmt.Fprintf(&b, "  --panel-width: %spx;\n  --content-width: %spx;\n  --motion-duration: %dms;\n  --motion-easing: cubic-bezier(%s, %s, %s, %s);\n",
		num(t.Layout.PanelWidth), num(t.Layout.ContentWidth), t.Motion.DurationMs, num(e[0]), num(e[1]), num(e[2]), num(e[3]))
	b.WriteString(t.webColors("  ", t.Platform.Web.Light, func(p tokenPair) string { return p.Light }, func(f tokenFill) string { return f.Light }))
	b.WriteString("}\n@media (prefers-color-scheme: dark) {\n  :root {\n")
	b.WriteString(t.webColors("    ", t.Platform.Web.Dark, func(p tokenPair) string { return p.Dark }, func(f tokenFill) string { return f.Dark }))
	b.WriteString("  }\n}\n")
	return b.String()
}

func (t *designTokens) webColors(indent string, web tokenWebColors, pick func(tokenPair) string, fill func(tokenFill) string) string {
	var b strings.Builder
	color := func(name string) string { p, _ := t.textColor(name); return pick(p) }
	primary, destructive := t.Color.Fill.Primary, t.Color.Fill.Destructive
	for _, item := range [][2]string{{"bg", web.Bg}, {"surface", web.Surface}, {"control", web.Control}, {"line", web.Line}, {"edge", web.Edge}, {"text", web.Text},
		{"secondary", color("secondaryText")}, {"blue", color("link")}, {"blue-tint", web.BlueTint}, {"green", color("positive")}, {"orange", color("caution")},
		{"red", color("critical")}, {"red-tint", web.RedTint}, {"orange-tint", web.OrangeTint}, {"fill", fill(primary)}, {"on-fill", primary.TextOn},
		{"danger-fill", fill(destructive)}, {"on-danger-fill", destructive.TextOn}} {
		fmt.Fprintf(&b, "%s--%s: %s;\n", indent, item[0], strings.ToLower(item[1]))
	}
	return b.String()
}

func (t *designTokens) xaml() string {
	var b strings.Builder
	argb := func(v string) string { return "#FF" + strings.ToUpper(v[1:]) }
	fmt.Fprintf(&b, "<!-- %s -->\n", tokenHeader)
	b.WriteString("<ResourceDictionary xmlns=\"http://schemas.microsoft.com/winfx/2006/xaml/presentation\" xmlns:x=\"http://schemas.microsoft.com/winfx/2006/xaml\">\n")
	// In a contrast theme the system colors replace every token color, following Microsoft's pairing table
	// (learn.microsoft.com/windows/apps/design/accessibility/high-contrast-themes). Text, including secondary
	// text (GrayText is for disabled content only), uses WindowText; links use Hotlight, for hyperlinks only.
	// Both fills are buttons, so they use the ButtonFace and ButtonText pair. Brushes resolve the system color
	// with ThemeResource so they follow a switch between contrast themes at run time.
	highContrast := map[string]string{"Positive": "SystemColorWindowTextColor", "Caution": "SystemColorWindowTextColor", "Critical": "SystemColorWindowTextColor",
		"SecondaryText": "SystemColorWindowTextColor", "Link": "SystemColorHotlightColor",
		"PrimaryFill": "SystemColorButtonFaceColor", "PrimaryTextOn": "SystemColorButtonTextColor",
		"DestructiveFill": "SystemColorButtonFaceColor", "DestructiveTextOn": "SystemColorButtonTextColor"}
	b.WriteString("  <ResourceDictionary.ThemeDictionaries>\n")
	for _, theme := range []string{"Light", "Dark", "HighContrast"} {
		fmt.Fprintf(&b, "    <ResourceDictionary x:Key=\"%s\">\n", theme)
		emit := func(key, light, dark string) {
			switch theme {
			case "HighContrast":
				fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"Aq%sBrush\" Color=\"{ThemeResource %s}\" />\n", key, highContrast[key])
			case "Light":
				fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"Aq%sBrush\" Color=\"%s\" />\n", key, argb(light))
			default:
				fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"Aq%sBrush\" Color=\"%s\" />\n", key, argb(dark))
			}
		}
		for _, c := range t.textColors() {
			emit(upperFirst(c.Name), c.Light, c.Dark)
		}
		for _, fill := range []struct {
			Name string
			tokenFill
		}{{"Primary", t.Color.Fill.Primary}, {"Destructive", t.Color.Fill.Destructive}} {
			emit(fill.Name+"Fill", fill.Light, fill.Dark)
			emit(fill.Name+"TextOn", fill.TextOn, fill.TextOn)
		}
		b.WriteString("    </ResourceDictionary>\n")
	}
	b.WriteString("  </ResourceDictionary.ThemeDictionaries>\n")
	for _, v := range t.spaces() {
		fmt.Fprintf(&b, "  <Thickness x:Key=\"AqSpace%s\">%s</Thickness>\n", v.Name, num(v.Value))
	}
	for _, v := range t.radii() {
		fmt.Fprintf(&b, "  <CornerRadius x:Key=\"AqRadius%s\">%s</CornerRadius>\n", strings.ToUpper(v.Name), num(v.Value))
	}
	// Tone styles map Go's tone to its text color (the tone table in tokens.json), so no shell chooses a color
	// itself. Fluent has no destructive button style, so this one overrides the button resources its template reads.
	for _, tone := range []struct{ Name, Color string }{{"Neutral", t.Tone.Neutral}, {"Positive", t.Tone.Positive}, {"Caution", t.Tone.Caution}, {"Critical", t.Tone.Critical}} {
		fmt.Fprintf(&b, "  <Style x:Key=\"AqTone%sText\" TargetType=\"TextBlock\">\n    <Setter Property=\"Foreground\" Value=\"{ThemeResource Aq%sBrush}\" />\n  </Style>\n", tone.Name, upperFirst(tone.Color))
		fmt.Fprintf(&b, "  <Style x:Key=\"AqTone%sCaptionText\" TargetType=\"TextBlock\" BasedOn=\"{StaticResource CaptionTextBlockStyle}\">\n    <Setter Property=\"Foreground\" Value=\"{ThemeResource Aq%sBrush}\" />\n  </Style>\n", tone.Name, upperFirst(tone.Color))
		// The status word is bold on the Mac; the strong variant keeps the type ramp's weight and only changes the color.
		fmt.Fprintf(&b, "  <Style x:Key=\"AqTone%sStrongText\" TargetType=\"TextBlock\" BasedOn=\"{StaticResource BodyStrongTextBlockStyle}\">\n    <Setter Property=\"Foreground\" Value=\"{ThemeResource Aq%sBrush}\" />\n  </Style>\n", tone.Name, upperFirst(tone.Color))
	}
	// Fluent has no destructive button style. The resting state takes the destructive fill; the template's own
	// hover and pressed colors still apply, which keep their own contrast.
	b.WriteString("  <Style x:Key=\"AqDestructiveButtonStyle\" TargetType=\"Button\" BasedOn=\"{StaticResource DefaultButtonStyle}\">\n")
	b.WriteString("    <Setter Property=\"Background\" Value=\"{ThemeResource AqDestructiveFillBrush}\" />\n")
	b.WriteString("    <Setter Property=\"Foreground\" Value=\"{ThemeResource AqDestructiveTextOnBrush}\" />\n")
	b.WriteString("    <Setter Property=\"BorderBrush\" Value=\"{ThemeResource AqDestructiveFillBrush}\" />\n  </Style>\n")
	e := t.Motion.Easing
	fmt.Fprintf(&b, "  <x:Double x:Key=\"AqPanelWidth\">%s</x:Double>\n  <x:Double x:Key=\"AqContentWidth\">%s</x:Double>\n", num(t.Layout.PanelWidth), num(t.Layout.ContentWidth))
	fmt.Fprintf(&b, "  <x:Double x:Key=\"AqMotionDurationMs\">%d</x:Double>\n  <KeySpline x:Key=\"AqMotionKeySpline\" ControlPoint1=\"%s,%s\" ControlPoint2=\"%s,%s\" />\n",
		t.Motion.DurationMs, num(e[0]), num(e[1]), num(e[2]), num(e[3]))
	fmt.Fprintf(&b, "  <x:Double x:Key=\"AqMarkMiterLimit\">%s</x:Double>\n", num(t.Mark.MiterLimit))
	for i, layer := range t.Mark.Layers {
		fmt.Fprintf(&b, "  <x:String x:Key=\"AqMarkLayer%d\">%s</x:String>\n", i+1, layer)
	}
	fmt.Fprintf(&b, "  <x:String x:Key=\"AqMarkPlateOutline\">%s</x:String>\n  <x:String x:Key=\"AqMarkPlateSolid\">%s</x:String>\n", t.Mark.PlateOutline, t.Mark.PlateSolid)
	for _, key := range []string{"paused", "attention"} {
		fmt.Fprintf(&b, "  <x:String x:Key=\"AqMark%sHoles\">%s</x:String>\n", upperFirst(key), holesPath(t.holes(key)))
	}
	b.WriteString("</ResourceDictionary>\n")
	return b.String()
}

// holesPath draws each hole [x, y, width, height] as a closed rectangle subpath.
func holesPath(holes [][]float64) string {
	parts := make([]string, len(holes))
	for i, h := range holes {
		parts[i] = fmt.Sprintf("M%s %s h%s v%s h-%s Z", num(h[0]), num(h[1]), num(h[2]), num(h[3]), num(h[2]))
	}
	return strings.Join(parts, " ")
}

// gtkCSS names every color aq_<token>_<appearance> in snake case.
func (t *designTokens) gtkCSS() string {
	var b strings.Builder
	fmt.Fprintf(&b, "/* %s Load with GtkCssProvider; skip in high contrast. */\n", tokenHeader)
	for _, appearance := range []string{"light", "dark"} {
		pick := func(light, dark string) string {
			if appearance == "light" {
				return strings.ToUpper(light)
			}
			return strings.ToUpper(dark)
		}
		for _, c := range t.textColors() {
			fmt.Fprintf(&b, "@define-color aq_%s_%s %s;\n", snake(c.Name), appearance, pick(c.Light, c.Dark))
		}
		for _, fill := range []struct {
			Name string
			tokenFill
		}{{"primary", t.Color.Fill.Primary}, {"destructive", t.Color.Fill.Destructive}} {
			fmt.Fprintf(&b, "@define-color aq_%s_fill_%s %s;\n@define-color aq_%s_text_on_%s %s;\n", fill.Name, appearance, pick(fill.Light, fill.Dark), fill.Name, appearance, strings.ToUpper(fill.TextOn))
		}
	}
	// Tone, link and destructive rules. The app puts aq-light or aq-dark on its windows from
	// AdwStyleManager, and neither class in a high-contrast setting, so these rules then stay off.
	// Every other color stays the platform's own.
	b.WriteString("\n")
	for _, appearance := range []string{"light", "dark"} {
		for _, tone := range []struct{ Name, Color string }{{"neutral", t.Tone.Neutral}, {"positive", t.Tone.Positive}, {"caution", t.Tone.Caution}, {"critical", t.Tone.Critical}} {
			fmt.Fprintf(&b, ".aq-%s .aq-tone-%s { color: @aq_%s_%s; }\n", appearance, tone.Name, snake(tone.Color), appearance)
		}
		fmt.Fprintf(&b, ".aq-%s .aq-link { color: @aq_link_%s; }\n", appearance, appearance)
		fmt.Fprintf(&b, ".aq-%s button.destructive-action { background-color: @aq_destructive_fill_%s; color: @aq_destructive_text_on_%s; }\n", appearance, appearance, appearance)
	}
	return b.String()
}

// markPathData is the mark of a state as SVG path data: the union of every stroke shape (filled with the
// nonzero rule) and the plate with its holes (filled even-odd).
func (t *designTokens) markPathData(state namedState) (union []string, solid string) {
	m := t.Mark
	line := strokeStyle{m.StrokeWidth / 2, m.LineCap, m.LineJoin, m.MiterLimit}
	dashed := strokeStyle{m.StrokeWidth / 2, m.DashedLineCap, m.LineJoin, m.MiterLimit}
	for _, layer := range m.Layers {
		p, _ := parseMarkPath(layer)
		union = append(union, strokeRun(p.points, false, line)...)
	}
	if state.Plate == "outline" {
		p, _ := parseMarkPath(m.PlateOutline)
		if state.Dashed {
			loop := append(append([]point{}, p.points...), p.points[0])
			for _, run := range dashRuns(loop, m.Dash[0], m.Dash[1]) {
				union = append(union, strokeRun(run, false, dashed)...)
			}
		} else {
			union = append(union, strokeRun(p.points, true, line)...)
		}
	} else {
		solid = m.PlateSolid
		if state.Holes != "" {
			solid += " " + holesPath(t.holes(state.Holes))
		}
	}
	return union, solid
}

// svg draws one state as filled shapes only. GTK recolors a symbolic icon by filling its paths and
// ignores strokes, so every stroke of the mark is converted to a filled outline.
func (t *designTokens) svg(state namedState) string {
	m := t.Mark
	union, solid := t.markPathData(state)
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- %s -->\n", tokenHeader)
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%s\" height=\"%s\" viewBox=\"0 0 %s %s\">\n", num(m.Grid), num(m.Grid), num(m.Grid), num(m.Grid))
	// Every shape winds the same way, so the nonzero rule fills their union.
	fmt.Fprintf(&b, "  <path d=\"%s\" fill=\"#000000\" />\n", strings.Join(union, " "))
	if solid != "" {
		fmt.Fprintf(&b, "  <path d=\"%s\" fill=\"#000000\" fill-rule=\"evenodd\" />\n", solid)
	}
	b.WriteString("</svg>\n")
	return b.String()
}

func round4(v float64) string { return num(math.Round(v*1e4) / 1e4) }

// strokeStyle is the mark's stroke: half width, cap and join keywords from tokens.json.
type strokeStyle struct {
	hw         float64
	cap, join  string
	miterLimit float64
}

// strokeRun converts a polyline into filled shapes: a rectangle per segment, the join of each corner
// (round wedge, bevel triangle, or a miter up to miterLimit) and, for an open run,
// the cap at each end. A closed run wraps its last corner to the first point and has no caps.
// Every shape winds the same way (negative area), so the nonzero rule fills their union.
func strokeRun(poly []point, closed bool, style strokeStyle) []string {
	hw := style.hw
	n := len(poly)
	segments := n - 1
	if closed {
		segments = n
	}
	dir := func(i int) (float64, float64) {
		a, b := poly[i%n], poly[(i+1)%n]
		length := math.Hypot(b[0]-a[0], b[1]-a[1])
		return (b[0] - a[0]) / length, (b[1] - a[1]) / length
	}
	// quad is the rectangle of a segment from a to b.
	quad := func(a, b point, dx, dy float64) string {
		nx, ny := -dy*hw, dx*hw
		return fmt.Sprintf("M%s %s L%s %s L%s %s L%s %s Z",
			round4(a[0]+nx), round4(a[1]+ny), round4(b[0]+nx), round4(b[1]+ny), round4(b[0]-nx), round4(b[1]-ny), round4(a[0]-nx), round4(a[1]-ny))
	}
	var shapes []string
	for i := 0; i < segments; i++ {
		dx, dy := dir(i)
		shapes = append(shapes, quad(poly[i%n], poly[(i+1)%n], dx, dy))
	}
	if !closed {
		firstDx, firstDy := dir(0)
		lastDx, lastDy := dir(n - 2)
		for _, end := range []struct {
			at     point
			dx, dy float64
		}{{poly[0], -firstDx, -firstDy}, {poly[n-1], lastDx, lastDy}} {
			switch style.cap {
			case "round":
				shapes = append(shapes, fmt.Sprintf("M%s %s a%s %s 0 1 0 %s 0 a%s %s 0 1 0 -%s 0 Z",
					round4(end.at[0]-hw), round4(end.at[1]), num(hw), num(hw), num(2*hw), num(hw), num(hw), num(2*hw)))
			case "square":
				far := point{end.at[0] + end.dx*hw, end.at[1] + end.dy*hw}
				shapes = append(shapes, quad(end.at, far, end.dx, end.dy))
			}
		}
	}
	for i := 0; i < n; i++ {
		if !closed && (i == 0 || i == n-1) {
			continue
		}
		d1x, d1y := dir((i - 1 + n) % n)
		d2x, d2y := dir(i)
		cross := d1x*d2y - d1y*d2x
		if math.Abs(cross) < 1e-9 {
			continue
		}
		// The outer side of the turn is opposite the direction it turns toward.
		side := 1.0
		if cross > 0 {
			side = -1
		}
		p := poly[i]
		ax, ay := -d1y*hw*side, d1x*hw*side
		bx, by := -d2y*hw*side, d2x*hw*side
		// Wind the wedge like the rectangles: from a to b with (a x b) negative.
		if ax*by-ay*bx > 0 {
			ax, ay, bx, by = bx, by, ax, ay
		}
		start, end := fmt.Sprintf("M%s %s L%s %s", round4(p[0]), round4(p[1]), round4(p[0]+ax), round4(p[1]+ay)), fmt.Sprintf("%s %s Z", round4(p[0]+bx), round4(p[1]+by))
		switch style.join {
		case "round":
			shapes = append(shapes, fmt.Sprintf("%s A%s %s 0 0 0 %s", start, num(hw), num(hw), end))
		case "miter":
			if dot := ax*bx + ay*by; hw*hw+dot > 0 {
				scale := hw * hw / (hw*hw + dot)
				if tx, ty := (ax+bx)*scale, (ay+by)*scale; math.Hypot(tx, ty)/hw <= style.miterLimit {
					shapes = append(shapes, fmt.Sprintf("%s L%s %s L%s", start, round4(p[0]+tx), round4(p[1]+ty), end))
					continue
				}
			}
			fallthrough // beyond the miter limit a miter becomes a bevel
		default:
			shapes = append(shapes, fmt.Sprintf("%s L%s", start, end))
		}
	}
	return shapes
}

// dashRuns splits a polyline into its "on" runs of a dash pattern that starts "on" at the first point.
func dashRuns(poly []point, on, off float64) [][]point {
	var cuts []float64
	total := 0.0
	for i := 0; i+1 < len(poly); i++ {
		cuts = append(cuts, total)
		total += math.Hypot(poly[i+1][0]-poly[i][0], poly[i+1][1]-poly[i][1])
	}
	for s := 0.0; s < total; s += on + off {
		cuts = append(cuts, s, s+on)
	}
	cuts = append(cuts, total)
	sort.Float64s(cuts)
	at := func(s float64) point {
		walked := 0.0
		for i := 0; i+1 < len(poly); i++ {
			length := math.Hypot(poly[i+1][0]-poly[i][0], poly[i+1][1]-poly[i][1])
			if s <= walked+length+1e-9 {
				f := (s - walked) / length
				return point{poly[i][0] + f*(poly[i+1][0]-poly[i][0]), poly[i][1] + f*(poly[i+1][1]-poly[i][1])}
			}
			walked += length
		}
		return poly[len(poly)-1]
	}
	var runs [][]point
	var current []point
	for i := 0; i+1 < len(cuts); i++ {
		a, b := cuts[i], cuts[i+1]
		if b-a < 1e-9 {
			continue
		}
		if math.Mod((a+b)/2, on+off) < on {
			if current == nil {
				current = []point{at(a)}
			}
			current = append(current, at(b))
			continue
		}
		if current != nil {
			runs = append(runs, current)
			current = nil
		}
	}
	if current != nil {
		runs = append(runs, current)
	}
	return runs
}

// destructiveButtonXAML is a per-element resource dictionary for a button: WinUI styles cannot carry resources,
// so a destructive button loads this as its own Resources and keeps its fill in every state. A style alone
// (AqDestructiveButtonStyle) would turn the button grey when the pointer is over it or presses it.
func (t *designTokens) destructiveButtonXAML() string {
	var b strings.Builder
	argb := func(v string) string { return "#FF" + strings.ToUpper(v[1:]) }
	fill := t.Color.Fill.Destructive
	fmt.Fprintf(&b, "<!-- %s -->\n", tokenHeader)
	b.WriteString("<ResourceDictionary xmlns=\"http://schemas.microsoft.com/winfx/2006/xaml/presentation\" xmlns:x=\"http://schemas.microsoft.com/winfx/2006/xaml\">\n  <ResourceDictionary.ThemeDictionaries>\n")
	for _, theme := range []string{"Light", "Dark", "HighContrast"} {
		fmt.Fprintf(&b, "    <ResourceDictionary x:Key=\"%s\">\n", theme)
		back := argb(fill.Light)
		if theme == "Dark" {
			back = argb(fill.Dark)
		}
		color := func(hex, system string) string {
			if theme == "HighContrast" {
				return "{ThemeResource " + system + "}"
			}
			return hex
		}
		pick := func(pair tokenPair) string {
			if theme == "Dark" {
				return argb(pair.Dark)
			}
			return argb(pair.Light)
		}
		// The disabled state is left to the theme, so a disabled Cancel looks disabled.
		for _, state := range []struct{ Name, Fill string }{{"", back}, {"PointerOver", pick(t.Color.Fill.DestructiveStates.Hover)}, {"Pressed", pick(t.Color.Fill.DestructiveStates.Pressed)}} {
			fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"ButtonBackground%s\" Color=\"%s\" />\n", state.Name, color(state.Fill, "SystemColorButtonFaceColor"))
			fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"ButtonForeground%s\" Color=\"%s\" />\n", state.Name, color(argb(fill.TextOn), "SystemColorButtonTextColor"))
			fmt.Fprintf(&b, "      <SolidColorBrush x:Key=\"ButtonBorderBrush%s\" Color=\"%s\" />\n", state.Name, color(state.Fill, "SystemColorButtonTextColor"))
		}
		b.WriteString("    </ResourceDictionary>\n")
	}
	b.WriteString("  </ResourceDictionary.ThemeDictionaries>\n</ResourceDictionary>\n")
	return b.String()
}
