package tooling

import (
	"bytes"
	"encoding/binary"
	"hash/adler32"
	"hash/crc32"
	"image"
	"image/color"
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

	// Bit-identical output on every platform is part of the contract (`tokens --check` runs on arm64 and amd64):
	// Go fuses a multiply and an add into one rounding on arm64 and not on amd64, and the math package's
	// trigonometry differs in its last bit with it. So geometry is quantized to a binary grid fine enough to be
	// invisible (1/65536 px) and coarse enough that every product and sum below is exact in float64, whatever
	// the instruction set, and coverage and color are integers.
	sizes := []int{16, 24, 32, 48, 64, 256}
	frames := make([][]byte, len(sizes))
	for i, size := range sizes {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		const sub = 4
		n := float64(size)
		pad := quantize(float64(n * 0.16))
		scale := float64(n-float64(2*pad)) / t.Mark.Grid
		radius := quantize(float64(n * 0.22))
		fit := func(polygons [][]point) [][]point {
			out := make([][]point, len(polygons))
			for j, polygon := range polygons {
				for _, p := range polygon {
					out[j] = append(out[j], point{quantize(float64(pad + float64(p[0]*scale))), quantize(float64(pad + float64(p[1]*scale)))})
				}
			}
			return out
		}
		glyphNonZero, glyphEvenOdd := fit(nonzero), fit(evenOdd)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				plateHits, glyphHits := 0, 0
				for sy := 0; sy < sub; sy++ {
					for sx := 0; sx < sub; sx++ {
						px, py := float64(x)+(float64(sx)+0.5)/sub, float64(y)+(float64(sy)+0.5)/sub
						if !insideRounded(px, py, n, radius) {
							continue
						}
						plateHits++
						if windingNonZero(glyphNonZero, px, py) || crossingsOdd(glyphEvenOdd, px, py) {
							glyphHits++
						}
					}
				}
				if plateHits == 0 {
					continue
				}
				blend := func(back, front uint8) uint8 {
					return uint8((int(back)*(plateHits-glyphHits) + int(front)*glyphHits + plateHits/2) / plateHits)
				}
				img.SetNRGBA(x, y, color.NRGBA{blend(plate[0], glyph[0]), blend(plate[1], glyph[1]), blend(plate[2], glyph[2]), uint8((255*plateHits + sub*sub/2) / (sub * sub))})
			}
		}
		frames[i] = storedPNG(img)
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

// quantize rounds to a multiple of 1/65536, a binary fraction, so later arithmetic on it is exact.
func quantize(v float64) float64 { return math.Round(v*65536) / 65536 }

func insideRounded(x, y, size, radius float64) bool {
	cx, cy := math.Min(math.Max(x, radius), size-radius), math.Min(math.Max(y, radius), size-radius)
	dx, dy := x-cx, y-cy
	return float64(dx*dx)+float64(dy*dy) <= float64(radius*radius)
}

// windingNonZero reports whether the nonzero rule fills the point.
func windingNonZero(polygons [][]point, x, y float64) bool {
	winding := 0
	forEachEdge(polygons, func(a, b point) {
		if (a[1] <= y) != (b[1] <= y) {
			cross := float64((b[0]-a[0])*(y-a[1])) - float64((x-a[0])*(b[1]-a[1]))
			if b[1] > a[1] && cross > 0 {
				winding++
			} else if b[1] <= a[1] && cross < 0 {
				winding--
			}
		}
	})
	return winding != 0
}

// crossingsOdd reports whether the even-odd rule fills the point. The comparison is the cross-multiplied form of
// x < a.x + (y-a.y)*(b.x-a.x)/(b.y-a.y), which has no division to round.
func crossingsOdd(polygons [][]point, x, y float64) bool {
	odd := false
	forEachEdge(polygons, func(a, b point) {
		if (a[1] <= y) == (b[1] <= y) {
			return
		}
		left, right := float64((x-a[0])*(b[1]-a[1])), float64((y-a[1])*(b[0]-a[0]))
		if (b[1] > a[1] && left < right) || (b[1] < a[1] && left > right) {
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

// storedPNG writes a PNG whose pixel data is zlib with stored (uncompressed) deflate blocks, assembled here and not
// by image/png: compress/flate may change its output between Go releases, even without compression, and the
// generated icon is compared byte for byte by `tokens --check` under whichever toolchain runs it.
func storedPNG(img *image.NRGBA) []byte {
	size := img.Bounds().Dx()
	raw := make([]byte, 0, size*(1+4*size))
	for y := 0; y < size; y++ {
		raw = append(raw, 0) // filter type none
		raw = append(raw, img.Pix[y*img.Stride:y*img.Stride+4*size]...)
	}
	data := []byte{0x78, 0x01} // zlib header: deflate, 32 KiB window, no dictionary, fastest
	for rest := raw; ; {
		n := min(len(rest), 65535)
		final := byte(0)
		if n == len(rest) {
			final = 1
		}
		data = append(data, final, byte(n), byte(n>>8), ^byte(n), ^byte(n>>8))
		data = append(data, rest[:n]...)
		rest = rest[n:]
		if final == 1 {
			break
		}
	}
	data = binary.BigEndian.AppendUint32(data, adler32.Checksum(raw))

	out := []byte("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, body []byte) {
		out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
		start := len(out)
		out = append(out, kind...)
		out = append(out, body...)
		out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[start:]))
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(size))
	header = binary.BigEndian.AppendUint32(header, uint32(size))
	chunk("IHDR", append(header, 8, 6, 0, 0, 0)) // 8 bits, RGBA, no interlace
	chunk("IDAT", data)
	chunk("IEND", nil)
	return out
}
