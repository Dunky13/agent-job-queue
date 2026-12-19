package tooling

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readTokens(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../design/tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// mutateTokens applies change to the decoded tokens.json and returns the new document.
func mutateTokens(t *testing.T, change func(root map[string]any)) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(readTokens(t)), &root); err != nil {
		t.Fatal(err)
	}
	change(root)
	data, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func at(root map[string]any, path ...string) map[string]any {
	node := root
	for _, key := range path {
		node = node[key].(map[string]any)
	}
	return node
}

func TestTokensRequireExactlyTheKnownShape(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"unknown top-level key":       func(r map[string]any) { r["extra"] = true },
		"unknown nested key":          func(r map[string]any) { at(r, "layout")["sidebar"] = 1 },
		"unknown note key (macos)":    func(r map[string]any) { at(r, "platform", "macos")["extra"] = "x" },
		"unknown note key (windows)":  func(r map[string]any) { at(r, "platform", "windows")["extra"] = "x" },
		"unknown note key (gtk)":      func(r map[string]any) { at(r, "platform", "gtk")["extra"] = "x" },
		"unknown note key (contrast)": func(r map[string]any) { at(r, "platform", "highContrast")["extra"] = "x" },
		"unknown note key (motion)":   func(r map[string]any) { at(r, "motion", "platform")["extra"] = "x" },
		"unknown color name":          func(r map[string]any) { c := at(r, "color", "text"); c["hyperlink"] = c["link"]; delete(c, "link") },
		"case-mismatched key": func(r map[string]any) {
			l := at(r, "layout")
			l["PanelWidth"] = l["panelWidth"]
			delete(l, "panelWidth")
		},
		"layout removed":                      func(r map[string]any) { delete(r, "layout") },
		"lineCap removed":                     func(r map[string]any) { delete(at(r, "mark"), "lineCap") },
		"easing removed":                      func(r map[string]any) { delete(at(r, "motion"), "easing") },
		"five easing values":                  func(r map[string]any) { at(r, "motion")["easing"] = []any{0.2, 0, 0, 1, 1} },
		"easing x out of range":               func(r map[string]any) { at(r, "motion")["easing"] = []any{1.5, 0, 0, 1} },
		"easing is not numbers":               func(r map[string]any) { at(r, "motion")["easing"] = []any{"a", 0, 0, 1} },
		"five-number hole":                    func(r map[string]any) { at(r, "mark", "holes")["paused"] = []any{[]any{1, 1, 1, 1, 1}} },
		"one-element dash":                    func(r map[string]any) { at(r, "mark")["dash"] = []any{1.5} },
		"zero dash":                           func(r map[string]any) { at(r, "mark")["dash"] = []any{0, 1.5} },
		"negative space":                      func(r map[string]any) { at(r, "space")["1"] = -4 },
		"null space":                          func(r map[string]any) { at(r, "space")["1"] = nil },
		"zero radius":                         func(r map[string]any) { at(r, "radius")["s"] = 0 },
		"zero panel width":                    func(r map[string]any) { at(r, "layout")["panelWidth"] = 0 },
		"zero hole width":                     func(r map[string]any) { at(r, "mark", "holes")["paused"] = []any{[]any{1, 1, 0, 1}} },
		"dashed solid plate":                  func(r map[string]any) { at(r, "mark", "states", "running")["dashed"] = true },
		"holes on outline plate":              func(r map[string]any) { at(r, "mark", "states", "idle")["holes"] = "paused" },
		"unknown holes name":                  func(r map[string]any) { at(r, "mark", "states", "paused")["holes"] = "tiny" },
		"unknown plate":                       func(r map[string]any) { at(r, "mark", "states", "idle")["plate"] = "double" },
		"state removed":                       func(r map[string]any) { delete(at(r, "mark", "states"), "paused") },
		"markup in lineJoin":                  func(r map[string]any) { at(r, "mark")["lineJoin"] = `round" onload="x` },
		"unknown lineCap":                     func(r map[string]any) { at(r, "mark")["lineCap"] = "pointy" },
		"bad hex":                             func(r map[string]any) { at(r, "color", "text", "positive")["light"] = "green" },
		"unknown tone":                        func(r map[string]any) { at(r, "tone")["neutral"] = "nothing" },
		"null section":                        func(r map[string]any) { r["motion"] = nil },
		"wrong type":                          func(r map[string]any) { at(r, "motion")["durationMs"] = "250" },
		"fractional duration":                 func(r map[string]any) { at(r, "motion")["durationMs"] = 250.5 },
		"missing primary fill":                func(r map[string]any) { delete(at(r, "color", "fill"), "primary") },
		"web tint not hex":                    func(r map[string]any) { at(r, "platform", "web", "light")["redTint"] = "pink" },
		"surfaces list emptied":               func(r map[string]any) { at(r, "contrast", "surfaces")["light"] = []any{} },
		"minimum below one":                   func(r map[string]any) { at(r, "contrast")["minimum"] = 0.5 },
		"path with relative command":          func(r map[string]any) { at(r, "mark")["plateOutline"] = "M8 2 l6 3 L8 8 Z" },
		"web surface not a reference surface": func(r map[string]any) { at(r, "platform", "web", "dark")["surface"] = "#888888" },
		"zero-length segment":                 func(r map[string]any) { at(r, "mark")["layers"] = []any{"M2 8 L2 8 L14 8"} },
		"repeated plate point":                func(r map[string]any) { at(r, "mark")["plateSolid"] = "M8 1.6 L8 1.6 L14.6 5 L8 8.4 Z" },
		"zero-length closing segment":         func(r map[string]any) { at(r, "mark")["plateOutline"] = "M8 2 L14 5 L8 8 L8 2 Z" },
		"layer closed with Z":                 func(r map[string]any) { at(r, "mark")["layers"] = []any{"M2 8 L8 11 L14 8 Z"} },
		"plate without Z":                     func(r map[string]any) { at(r, "mark")["plateOutline"] = "M8 2 L14 5 L8 8 L2 5" },
		"point off the grid":                  func(r map[string]any) { at(r, "mark")["layers"] = []any{"M2 8 L8 11 L17 8"} },
		"hole off the grid":                   func(r map[string]any) { at(r, "mark", "holes")["paused"] = []any{[]any{15.5, 3, 1.2, 3}} },
		"empty hole list":                     func(r map[string]any) { at(r, "mark", "holes")["attention"] = []any{} },
		"explicitly empty holes name":         func(r map[string]any) { at(r, "mark", "states", "paused")["holes"] = "" },
		"easing y out of range":               func(r map[string]any) { at(r, "motion")["easing"] = []any{0.2, -0.1, 0, 1} },
		"easing y above one":                  func(r map[string]any) { at(r, "motion")["easing"] = []any{0.2, 0, 0, 1.2} },
		"miterLimit removed":                  func(r map[string]any) { delete(at(r, "mark"), "miterLimit") },
		"miterLimit below one":                func(r map[string]any) { at(r, "mark")["miterLimit"] = 0.5 },
		"reversing layer":                     func(r map[string]any) { at(r, "mark")["layers"] = []any{"M2 8 L14 8 L2 8"} },
		"fluent surface not hex":              func(r map[string]any) { at(r, "contrast", "fluent", "dark")["card"] = "grey" },
		"fluent surface removed":              func(r map[string]any) { delete(at(r, "contrast", "fluent", "light"), "micaAlt") },
		"unknown fluent surface":              func(r map[string]any) { at(r, "contrast", "fluent", "light")["extra"] = "#FFFFFF" },
		"unsupported version":                 func(r map[string]any) { r["version"] = 2 },
		"layers emptied":                      func(r map[string]any) { at(r, "mark")["layers"] = []any{} },
		"hole list as object":                 func(r map[string]any) { at(r, "mark", "holes")["paused"] = map[string]any{} },
		"easing y free but not numeric":       func(r map[string]any) { at(r, "motion")["easing"] = []any{0.2, nil, 0, 1} },
	} {
		if _, err := parseTokens(mutateTokens(t, change)); err == nil {
			t.Errorf("%s: accepted invalid tokens", name)
		}
	}
	for name, data := range map[string]string{"trailing data": readTokens(t) + "{}", "not json": "{", "empty": ""} {
		if _, err := parseTokens([]byte(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := parseTokens([]byte(readTokens(t))); err != nil {
		t.Fatalf("committed tokens rejected: %v", err)
	}
}

func TestTokensContrastGateRejectsLowContrast(t *testing.T) {
	for name, item := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"text on a surface":        {func(r map[string]any) { at(r, "color", "text", "caution")["light"] = "#FFB34D" }, "light caution #FFB34D on #FFFFFF"},
		"text on a fluent surface": {func(r map[string]any) { at(r, "contrast", "fluent", "light")["micaAlt"] = "#707070" }, "light caution #8F4300 on #707070"},
		"text on a tint":           {func(r map[string]any) { at(r, "platform", "web", "light")["blueTint"] = "#3377CC" }, "light link on blueTint"},
		"web text on a surface":    {func(r map[string]any) { at(r, "platform", "web", "light")["text"] = "#EEEEEE" }, "light web text #EEEEEE on #FFFFFF"},
		"destructive fill":         {func(r map[string]any) { at(r, "color", "fill", "destructive")["textOn"] = "#CCCCCC" }, "destructive textOn"},
		"primary fill":             {func(r map[string]any) { at(r, "color", "fill", "primary")["dark"] = "#99BBEE" }, "dark primary textOn"},
	} {
		if _, err := parseTokens(mutateTokens(t, item.change)); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Errorf("%s: passed the gate or failed differently: %v", name, err)
		}
	}
}

func TestParseMarkPath(t *testing.T) {
	for data, ok := range map[string]bool{
		"M2 8 L8 11 L14 8":       true,
		"M8 2 L14 5 L8 8 L2 5 Z": true,
		"M8 1.6 L14.6 5 Z":       true,
		"m2 8 l6 3":              false, // lowercase (relative) commands
		"M2 8 l6 3":              false,
		"M2 8 L8 11 Z L14 8":     false, // Z not last
		"L2 8 L8 11":             false, // missing M
		"M2 8 M8 11":             false, // second M
		"M2 8":                   false, // one point
		"M2 8 L8":                false, // missing coordinate
		"M2 8 L8 x":              false,
		"M2 8 C8 11 9 9 14 8":    false, // curves
		"M2 8 L1e2 3":            false,
		"M2 8 L.5 3":             false,
		"":                       false,
	} {
		if _, err := parseMarkPath(data); (err == nil) != ok {
			t.Errorf("parseMarkPath(%q) error = %v, want ok = %v", data, err, ok)
		}
	}
}

func TestTokensCheckMatchesCommittedFilesAndDetectsDrift(t *testing.T) {
	// The committed generated files are the golden output of design/tokens.json.
	if err := Tokens("../..", true); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "design", "tokens.json"), []byte(readTokens(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err == nil || !strings.Contains(err.Error(), "remote/static/tokens.css") {
		t.Fatalf("missing outputs were not reported: %v", err)
	}
	if err := Tokens(root, false); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err != nil {
		t.Fatalf("fresh output is stale: %v", err)
	}
	css := filepath.Join(root, "remote", "static", "tokens.css")
	if err := os.WriteFile(css, []byte("--red: #ff0000;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err == nil || !strings.Contains(err.Error(), "remote/static/tokens.css") {
		t.Fatalf("hand edit was not reported: %v", err)
	}
	if err := Tokens(root, false); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(root, "design", "mark", "retired.svg")
	if err := os.WriteFile(orphan, []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err == nil || !strings.Contains(err.Error(), "design/mark/retired.svg") {
		t.Fatalf("stale mark SVG was not reported: %v", err)
	}
	if err := Tokens(root, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("generation left a stale mark SVG behind")
	}
}

func wellFormed(t *testing.T, name string, data []byte) {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		if _, err := decoder.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatalf("%s is not well formed: %v", name, err)
		}
	}
}

func TestTokensGoldenOutputs(t *testing.T) {
	tokens, err := parseTokens([]byte(readTokens(t)))
	if err != nil {
		t.Fatal(err)
	}
	files := tokens.tokenFiles()
	if got := string(files["linux/data/tokens.css"]); !strings.Contains(got, ".aq-dark .aq-tone-neutral { color: @aq_secondary_text_dark; }") ||
		!strings.Contains(got, ".aq-light button.destructive-action { background-color: @aq_destructive_fill_light; color: @aq_destructive_text_on_light; }") {
		t.Errorf("linux/data/tokens.css lacks the tone and destructive rules:\n%s", got)
	}
	for path, want := range map[string]string{
		"remote/static/tokens.css":                 "    --red: #ffa29b;\n    --red-tint: #452a2a;",
		"native/Components/Tokens.generated.swift": `case .paused: State(plate: .solid, dashed: false, holes: Mark.pausedHoles)`,
		"linux/data/tokens.css":                    "@define-color aq_secondary_text_light #525258;",
		"windows/AgentQueue/Themes/Tokens.xaml":    `<SolidColorBrush x:Key="AqSecondaryTextBrush" Color="{ThemeResource SystemColorWindowTextColor}" />`,
		"design/mark/attention.svg":                `<path d="M8 1.6 L14.6 5 L8 8.4 L1.4 5 Z M7.4 3.2 h1.2 v2.2 h-1.2 Z M7.4 6 h1.2 v1 h-1.2 Z" fill="#000000" fill-rule="evenodd" />`,
	} {
		if !strings.Contains(string(files[path]), want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	for _, want := range []string{
		`<Style x:Key="AqTonePositiveText" TargetType="TextBlock">`,
		`<Setter Property="Foreground" Value="{ThemeResource AqSecondaryTextBrush}" />`,
		`<Style x:Key="AqDestructiveButtonStyle" TargetType="Button"`,
		`<Setter Property="Background" Value="{ThemeResource AqDestructiveFillBrush}" />`,
	} {
		if !strings.Contains(string(files["windows/AgentQueue/Themes/Tokens.xaml"]), want) {
			t.Errorf("Tokens.xaml lacks %q", want)
		}
	}
	if !strings.Contains(string(files["windows/AgentQueue/Themes/DestructiveButton.xaml"]), `<SolidColorBrush x:Key="ButtonBackgroundPointerOver" Color="#FF9E0F0F" />`) {
		t.Error("the destructive button dictionary has no darker hover fill")
	}
	if !strings.Contains(string(files["windows/AgentQueue/Themes/Tokens.xaml"]), `<Style x:Key="AqTonePositiveStrongText" TargetType="TextBlock" BasedOn="{StaticResource BodyStrongTextBlockStyle}">`) {
		t.Error("Tokens.xaml lacks the strong tone styles")
	}
	if len(files) != 6+len(tokens.states()) {
		t.Errorf("generated %d files", len(files))
	}
	for path, data := range files {
		if !strings.HasSuffix(path, ".ico") && !strings.Contains(string(data), tokenHeader) { // a binary has no comment to carry it
			t.Errorf("%s lacks the do-not-edit header", path)
		}
		if strings.HasSuffix(path, ".svg") || strings.HasSuffix(path, ".xaml") {
			wellFormed(t, path, data)
		}
		if strings.HasSuffix(path, ".svg") && (strings.Contains(string(data), "stroke") || strings.Contains(string(data), "currentColor")) {
			t.Errorf("%s keeps a stroke; symbolic icons are recolored by fill only", path)
		}
	}
	// A dashed outline is several separate dashes, an idle one is not.
	dashed := strings.Count(string(files["design/mark/draining.svg"]), "M")
	if idle := strings.Count(string(files["design/mark/idle.svg"]), "M"); dashed <= idle {
		t.Errorf("draining has %d subpaths, idle %d", dashed, idle)
	}
}

// The SVGs must follow lineCap, dashedLineCap and lineJoin, so they cannot drift from the macOS drawing.
func TestTokensSVGsHonourCapsAndJoins(t *testing.T) {
	render := func(cap, dashedCap, join string) map[string]string {
		data := mutateTokens(t, func(r map[string]any) {
			m := at(r, "mark")
			m["lineCap"], m["dashedLineCap"], m["lineJoin"] = cap, dashedCap, join
		})
		tokens, err := parseTokens(data)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		for _, state := range tokens.states() {
			files[state.Name] = tokens.svg(state)
		}
		return files
	}
	base := render("round", "butt", "round")
	if strings.Count(base["idle"], " a") != 8 { // two layers, a disc (two arcs) at each end
		t.Errorf("round caps: %d arcs", strings.Count(base["idle"], " a"))
	}
	if !strings.Contains(base["idle"], " A") {
		t.Error("round joins produce no arc wedge")
	}
	for name, got := range map[string]map[string]string{
		"butt caps":    render("butt", "butt", "round"),
		"square caps":  render("square", "butt", "round"),
		"miter joins":  render("round", "butt", "miter"),
		"bevel joins":  render("round", "butt", "bevel"),
		"round dashes": render("round", "round", "round"),
	} {
		if got["idle"] == base["idle"] && got["draining"] == base["draining"] {
			t.Errorf("%s did not change the SVGs", name)
		}
		for state, svg := range got {
			if strings.Contains(svg, "NaN") || strings.Contains(svg, "Inf") {
				t.Errorf("%s: %s has a non-finite coordinate", name, state)
			}
		}
	}
	if butt := render("butt", "butt", "round"); strings.Contains(butt["idle"], " a") {
		t.Error("butt caps still draw discs")
	}
	if bevel := render("round", "butt", "bevel"); strings.Contains(bevel["idle"], " A") {
		t.Error("bevel joins still draw arcs")
	}
	if round := render("round", "round", "round"); strings.Count(round["draining"], " a") <= strings.Count(base["draining"], " a") {
		t.Error("round dashed caps draw no extra discs")
	}
}

// A miter up to miterLimit is drawn as a spike; beyond it the join is a bevel, like NSBezierPath and SVG.
func TestStrokeRunMiterLimit(t *testing.T) {
	// The corner at (10, 0) closes to 20 degrees: 1/sin(10 degrees) is a miter ratio of about 5.76.
	poly := []point{{0, 0}, {10, 0}, {0, 3.6397}}
	join := func(limit float64) string {
		shapes := strokeRun(poly, false, strokeStyle{hw: 0.75, cap: "butt", join: "miter", miterLimit: limit})
		return shapes[len(shapes)-1] // the corner is the last shape
	}
	if miter := join(10); strings.Count(miter, " L") != 3 {
		t.Errorf("limit 10 should keep the miter tip: %s", miter)
	}
	if bevel := join(4); strings.Count(bevel, " L") != 2 {
		t.Errorf("limit 4 should bevel this corner: %s", bevel)
	}
}

func TestAppIconIsAPlatedMarkAtEveryWindowsSize(t *testing.T) {
	tokens, err := parseTokens([]byte(readTokens(t)))
	if err != nil {
		t.Fatal(err)
	}
	data := tokens.appIcon()
	if len(data) < 22 || data[2] != 1 || data[3] != 0 {
		t.Fatalf("not an ICO: % x", data[:6])
	}
	count := int(data[4])
	if count != 6 {
		t.Fatalf("%d images", count)
	}
	for i := 0; i < count; i++ {
		entry := data[6+16*i:]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		length := int(entry[8]) | int(entry[9])<<8 | int(entry[10])<<16 | int(entry[11])<<24
		offset := int(entry[12]) | int(entry[13])<<8 | int(entry[14])<<16 | int(entry[15])<<24
		img, err := png.Decode(bytes.NewReader(data[offset : offset+length]))
		if err != nil || img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Fatalf("frame %d is not a %d px PNG: %v", i, size, err)
		}
		// The corner is outside the plate, and the plate color is the primary fill where the glyph is not.
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Errorf("%d px: the corner is opaque", size)
		}
		if size == 256 {
			r, g, b, _ := img.At(20, 128).RGBA()
			if r>>8 != 0x00 || g>>8 != 0x58 || b>>8 != 0xB0 {
				t.Errorf("256 px plate is %02x%02x%02x, want the primary fill 0058b0", r>>8, g>>8, b>>8)
			}
			var white int
			for y := 0; y < 256; y++ {
				for x := 0; x < 256; x++ {
					if r, g, b, _ := img.At(x, y).RGBA(); r>>8 > 0xF0 && g>>8 > 0xF0 && b>>8 > 0xF0 {
						white++
					}
				}
			}
			if white < 500 {
				t.Errorf("the 256 px icon draws only %d white pixels of the mark", white)
			}
		}
	}
}

func TestFlattenSVGPathMatchesTheMarkSVGs(t *testing.T) {
	polygons := flattenSVGPath("M1.25 8 a0.75 0.75 0 1 0 1.5 0 a0.75 0.75 0 1 0 -1.5 0 Z M7.4 3.2 h1.2 v2.2 h-1.2 Z")
	if len(polygons) != 2 {
		t.Fatalf("%d polygons", len(polygons))
	}
	for _, p := range polygons[0] {
		if d := math.Hypot(p[0]-2, p[1]-8); math.Abs(d-0.75) > 1e-6 {
			t.Fatalf("a round cap point is %.4f from the center", d)
		}
	}
	if !crossingsOdd(polygons[1:], 8, 4) || crossingsOdd(polygons[1:], 9, 4) {
		t.Error("the hole rectangle does not cover exactly its area")
	}
}

// The icon is generated on arm64 and amd64 and under different Go releases (a Mac and a Linux CI runner) and `tokens --check` compares bytes. Go
// fuses multiply-adds on arm64 only, so any float rounding in the rasterizer would make the two disagree; this
// pins the output. After an intended change to the mark, the tokens or the rasterizer, run
// `go run ./cmd/queue-tool tokens` and update the digest from the failure message.
func TestAppIconBytesAreIdenticalOnEveryPlatform(t *testing.T) {
	tokens, err := parseTokens([]byte(readTokens(t)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(tokens.appIcon())
	const want = "f2dddfcf158d60ee0fc558a05706840210dbe555b0c46898028de104b5f9a374"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Errorf("the icon digest on %s/%s is %s, want %s", runtime.GOOS, runtime.GOARCH, got, want)
	}
}
