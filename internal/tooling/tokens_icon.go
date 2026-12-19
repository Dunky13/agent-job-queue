package tooling

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"
	"strings"
)

// appIcon renders the application icon (WP8): the running mark, white, on a rounded plate in the primary fill,
// at the sizes Windows asks for, as an ICO of PNG frames. Explorer, Start and the taskbar show it, so it must
// stand on any background, which is why it has a plate and the notification-area glyph (drawn at run time in
// the taskbar theme's color) does not. It reads the same mark data as the SVGs.
func (t *designTokens) appIcon() []byte {
	union, solid := t.markPathData(namedState{Name: "running", Plate: "solid"})
	var nonzero [][]point
	for _, d := range union {
		nonzero = append(nonzero, flattenSVGPath(d)...)
	}
	evenOdd := flattenSVGPath(solid)
	plate := hexColor(t.Color.Fill.Primary.Light)
	glyph := hexColor(t.Color.Fill.Primary.TextOn)

	sizes := []int{16, 24, 32, 48, 64, 256}
	frames := make([][]byte, len(sizes))
	for i, size := range sizes {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		const sub = 4
		n := float64(size)
		pad := n * 0.16
		scale := (n - 2*pad) / t.Mark.Grid
		radius := n * 0.22
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				var plateHits, glyphHits int
				for sy := 0; sy < sub; sy++ {
					for sx := 0; sx < sub; sx++ {
						px, py := float64(x)+(float64(sx)+0.5)/sub, float64(y)+(float64(sy)+0.5)/sub
						if !insideRounded(px, py, n, radius) {
							continue
						}
						plateHits++
						gx, gy := (px-pad)/scale, (py-pad)/scale
						if windingNonZero(nonzero, gx, gy) || crossingsOdd(evenOdd, gx, gy) {
							glyphHits++
						}
					}
				}
				if plateHits == 0 {
					continue
				}
				total := float64(sub * sub)
				cover := float64(glyphHits) / float64(plateHits)
				img.SetNRGBA(x, y, color.NRGBA{
					R: uint8(math.Round(float64(plate[0])*(1-cover) + float64(glyph[0])*cover)),
					G: uint8(math.Round(float64(plate[1])*(1-cover) + float64(glyph[1])*cover)),
					B: uint8(math.Round(float64(plate[2])*(1-cover) + float64(glyph[2])*cover)),
					A: uint8(math.Round(255 * float64(plateHits) / total)),
				})
			}
		}
		var frame bytes.Buffer
		if err := png.Encode(&frame, img); err != nil {
			panic(err) // an in-memory encode of a valid image cannot fail
		}
		frames[i] = frame.Bytes()
	}

	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, size := range sizes {
		dimension := uint8(size)
		if size >= 256 {
			dimension = 0 // 0 means 256 in an ICO directory entry
		}
		_ = binary.Write(&out, binary.LittleEndian, struct {
			Width, Height, Colors, Reserved uint8
			Planes, Bits                    uint16
			Size, Offset                    uint32
		}{dimension, dimension, 0, 0, 1, 32, uint32(len(frames[i])), uint32(offset)})
		offset += len(frames[i])
	}
	for _, frame := range frames {
		out.Write(frame)
	}
	return out.Bytes()
}

func hexColor(hex string) [3]uint8 {
	v, _ := strconv.ParseUint(hex[1:], 16, 32)
	return [3]uint8{uint8(v >> 16), uint8(v >> 8), uint8(v)}
}

func insideRounded(x, y, size, radius float64) bool {
	cx, cy := math.Min(math.Max(x, radius), size-radius), math.Min(math.Max(y, radius), size-radius)
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= radius*radius
}

// windingNonZero reports whether the nonzero rule fills the point.
func windingNonZero(polygons [][]point, x, y float64) bool {
	winding := 0
	forEachEdge(polygons, func(a, b point) {
		if (a[1] <= y) != (b[1] <= y) {
			cross := (b[0]-a[0])*(y-a[1]) - (x-a[0])*(b[1]-a[1])
			if b[1] > a[1] && cross > 0 {
				winding++
			} else if b[1] <= a[1] && cross < 0 {
				winding--
			}
		}
	})
	return winding != 0
}

// crossingsOdd reports whether the even-odd rule fills the point.
func crossingsOdd(polygons [][]point, x, y float64) bool {
	odd := false
	forEachEdge(polygons, func(a, b point) {
		if (a[1] <= y) != (b[1] <= y) && x < a[0]+(y-a[1])*(b[0]-a[0])/(b[1]-a[1]) {
			odd = !odd
		}
	})
	return odd
}

func forEachEdge(polygons [][]point, visit func(a, b point)) {
	for _, polygon := range polygons {
		for i := range polygon {
			visit(polygon[i], polygon[(i+1)%len(polygon)])
		}
	}
}

// flattenSVGPath reads the commands the mark generator writes (M, L, H, V, A and Z, absolute or relative) into
// closed polygons, arcs as short segments.
func flattenSVGPath(data string) [][]point {
	var polygons [][]point
	var current []point
	var at, start point
	fields := strings.FieldsFunc(data, func(r rune) bool { return r == ' ' || r == ',' })
	var tokens []string
	for _, field := range fields { // split a command letter off the number glued to it, "M8" or "a0.75"
		for len(field) > 0 {
			if strings.ContainsRune("MmLlHhVvAaZz", rune(field[0])) {
				tokens = append(tokens, field[:1])
				field = field[1:]
				continue
			}
			end := 1
			for end < len(field) && !strings.ContainsRune("MmLlHhVvAaZz", rune(field[end])) {
				end++
			}
			tokens = append(tokens, field[:end])
			field = field[end:]
		}
	}
	index := 0
	number := func() float64 {
		v, err := strconv.ParseFloat(tokens[index], 64)
		if err != nil {
			panic("mark path data: " + err.Error())
		}
		index++
		return v
	}
	command := "M"
	for index < len(tokens) {
		if strings.ContainsAny(tokens[index], "MmLlHhVvAaZz") {
			command = tokens[index]
			index++
		}
		relative := command == strings.ToLower(command)
		abs := func(x, y float64) point {
			if relative {
				return point{at[0] + x, at[1] + y}
			}
			return point{x, y}
		}
		switch strings.ToUpper(command) {
		case "M":
			at = abs(number(), number())
			start = at
			current = []point{at}
			polygons = append(polygons, nil)
			command = map[bool]string{true: "l", false: "L"}[relative]
		case "L":
			at = abs(number(), number())
			current = append(current, at)
		case "H":
			x := number()
			if relative {
				x += at[0]
			}
			at = point{x, at[1]}
			current = append(current, at)
		case "V":
			y := number()
			if relative {
				y += at[1]
			}
			at = point{at[0], y}
			current = append(current, at)
		case "A":
			r, _, _, large, sweep := number(), number(), number(), number() != 0, number() != 0
			end := abs(number(), number())
			current = append(current, arcPoints(at, end, r, large, sweep)...)
			at = end
		case "Z":
			polygons[len(polygons)-1] = current
			at = start
		}
	}
	return polygons
}

// arcPoints flattens a circular arc (the mark's round caps and joins) to a polyline ending at to.
func arcPoints(from, to point, r float64, large, sweep bool) []point {
	dx, dy := (from[0]-to[0])/2, (from[1]-to[1])/2
	if lambda := (dx*dx + dy*dy) / (r * r); lambda > 1 {
		r *= math.Sqrt(lambda)
	}
	factor := math.Sqrt(math.Max(0, (r*r*r*r-r*r*dy*dy-r*r*dx*dx)/(r*r*dy*dy+r*r*dx*dx)))
	if large == sweep {
		factor = -factor
	}
	cxp, cyp := factor*dy, -factor*dx
	cx, cy := cxp+(from[0]+to[0])/2, cyp+(from[1]+to[1])/2
	start := math.Atan2(dy-cyp, dx-cxp)
	delta := math.Atan2(-dy-cyp, -dx-cxp) - start
	if sweep && delta < 0 {
		delta += 2 * math.Pi
	} else if !sweep && delta > 0 {
		delta -= 2 * math.Pi
	}
	steps := int(math.Max(2, math.Ceil(math.Abs(delta)/(math.Pi/12))))
	var points []point
	for i := 1; i < steps; i++ {
		angle := start + delta*float64(i)/float64(steps)
		points = append(points, point{cx + r*math.Cos(angle), cy + r*math.Sin(angle)})
	}
	return append(points, to)
}
