// Package render turns a raw YUYV frame into an ASCII (optionally 24-bit color)
// string sized for the terminal. The luma (Y) plane is the brightness; the
// chroma (U/V) bytes drive color.
package render

import (
	"math"
	"strings"
)

// Built-in ramps, ordered EMPTY/least-ink → FULL/most-ink, so a bright pixel
// maps to a dense glyph (a natural "positive" image on a dark terminal).
const (
	// RampDetailed is the classic 70-glyph ramp, reversed to empty→full.
	RampDetailed = " .'`^\",:;Il!i><~+_-?][}{1)(|/tfjrxnuvczXYUJCLQ0OZmwqpdbkhao*#MW&8%B@$"
	// RampBlocks uses Unicode shading blocks — smooth and great with color.
	RampBlocks = " ░▒▓█"
	// RampSimple is a short, high-legibility ASCII ramp.
	RampSimple = " .:-=+*#%@"
)

// Ramps maps preset names (for the -ramp flag) to ramp strings.
var Ramps = map[string]string{
	"detailed": RampDetailed,
	"blocks":   RampBlocks,
	"simple":   RampSimple,
}

// Options configures a Renderer.
type Options struct {
	Ramp     string  // characters, empty→full
	Invert   bool    // flip the ramp (for light terminals / negative look)
	Color    bool    // emit 24-bit ANSI color per cell
	Contrast bool    // auto-stretch luma to use the full ramp
	Mirror   bool    // flip horizontally (selfie view)
	Gamma    float64 // >1 brightens midtones, <1 darkens; 1 = linear
}

// Fit computes the ASCII grid (outW×outH) that best fills a rows×cols terminal
// while preserving the source aspect ratio. Terminal cells are ~twice as tall
// as wide, so vertical resolution is halved; one row is reserved so the last
// line doesn't scroll the view.
func Fit(srcW, srcH, rows, cols int) (outW, outH int) {
	outW = cols
	outH = outW * srcH / (srcW * 2)
	if outH >= rows {
		outH = rows - 1
		outW = min(outH*srcW*2/srcH, cols)
	}
	return max(outW, 1), max(outH, 1)
}

// Frame describes one captured YUYV image.
type Frame struct {
	Data         []byte
	Width        int
	Height       int
	BytesPerLine int
}

// Renderer converts frames to strings, reusing buffers across calls.
type Renderer struct {
	opts     Options
	ramp     []rune
	sb       strings.Builder
	cellY    []int // per-cell average luma
	cellU    []int // per-cell average Cb
	cellV    []int // per-cell average Cr
	cells    int
	lut      [256]int // raw luma → ramp index, rebuilt per frame
	emaMin   float64  // smoothed contrast bounds (reduces flicker)
	emaMax   float64
	emaValid bool
}

// New builds a Renderer from opts.
func New(opts Options) *Renderer {
	if opts.Gamma <= 0 {
		opts.Gamma = 1
	}
	r := []rune(opts.Ramp)
	if len(r) < 2 {
		r = []rune(RampDetailed)
	}
	if opts.Invert {
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
	}
	return &Renderer{opts: opts, ramp: r}
}

// Render maps f down to outW×outH characters and returns the assembled frame
// (rows separated by '\n', color reset appended when color is on).
func (r *Renderer) Render(f Frame, outW, outH int) string {
	if outW < 1 || outH < 1 {
		return ""
	}
	r.ensure(outW * outH)
	r.sample(f, outW, outH)
	r.buildLUT()
	return r.emit(outW, outH)
}

// ensure (re)allocates the per-cell buffers when the grid size changes.
func (r *Renderer) ensure(n int) {
	if r.cells == n {
		return
	}
	r.cellY = make([]int, n)
	r.cellU = make([]int, n)
	r.cellV = make([]int, n)
	r.cells = n
}

// sample averages each source block's Y (and U/V when color is on) into the
// cell buffers, applying the horizontal mirror.
func (r *Renderer) sample(f Frame, outW, outH int) {
	for cy := 0; cy < outH; cy++ {
		y0 := cy * f.Height / outH
		y1 := (cy + 1) * f.Height / outH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for cx := 0; cx < outW; cx++ {
			// Mirror by sampling the block from the opposite side.
			src := cx
			if r.opts.Mirror {
				src = outW - 1 - cx
			}
			x0 := src * f.Width / outW
			x1 := (src + 1) * f.Width / outW
			if x1 <= x0 {
				x1 = x0 + 1
			}

			sumY, sumU, sumV, n := 0, 0, 0, 0
			for y := y0; y < y1; y++ {
				row := y * f.BytesPerLine
				for x := x0; x < x1; x++ {
					yi := row + x*2 // luma byte for pixel x
					if yi >= len(f.Data) {
						continue
					}
					sumY += int(f.Data[yi])
					if r.opts.Color {
						// YUYV macropixel: [Y0 U Y1 V] per 2 pixels.
						base := row + (x/2)*4
						if base+3 < len(f.Data) {
							sumU += int(f.Data[base+1])
							sumV += int(f.Data[base+3])
						}
					}
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			idx := cy*outW + cx
			r.cellY[idx] = sumY / n
			if r.opts.Color {
				r.cellU[idx] = sumU / n
				r.cellV[idx] = sumV / n
			}
		}
	}
}

// buildLUT computes the luma→ramp-index table for this frame, folding in the
// auto-contrast stretch (with temporal smoothing) and gamma.
func (r *Renderer) buildLUT() {
	rampMax := len(r.ramp) - 1
	lo, hi := 0.0, 255.0

	if r.opts.Contrast && r.cells > 0 {
		mn, mx := 255, 0
		for i := 0; i < r.cells; i++ {
			v := r.cellY[i]
			if v < mn {
				mn = v
			}
			if v > mx {
				mx = v
			}
		}
		if mx-mn < 8 { // nearly flat frame: don't amplify noise
			mn, mx = 0, 255
		}
		// Exponential moving average so contrast doesn't pump frame-to-frame.
		if r.emaValid {
			r.emaMin = 0.7*r.emaMin + 0.3*float64(mn)
			r.emaMax = 0.7*r.emaMax + 0.3*float64(mx)
		} else {
			r.emaMin, r.emaMax = float64(mn), float64(mx)
			r.emaValid = true
		}
		lo, hi = r.emaMin, r.emaMax
	}

	span := hi - lo
	if span < 1 {
		span = 1
	}
	invGamma := 1.0 / r.opts.Gamma
	for i := 0; i < 256; i++ {
		t := (float64(i) - lo) / span
		t = math.Max(0, math.Min(1, t))
		if invGamma != 1 {
			t = math.Pow(t, invGamma)
		}
		r.lut[i] = int(t*float64(rampMax) + 0.5)
	}
}

// emit assembles the final string, run-length coding color escapes so a color
// is only re-sent when it changes.
func (r *Renderer) emit(outW, outH int) string {
	r.sb.Reset()
	// Rough capacity: a glyph is up to 3 bytes; color escapes are amortized.
	r.sb.Grow((outW*4 + 1) * outH)

	lastR, lastG, lastB := -1, -1, -1
	for cy := 0; cy < outH; cy++ {
		for cx := 0; cx < outW; cx++ {
			idx := cy*outW + cx
			if r.opts.Color {
				cr, cg, cb := yuvToRGB(r.cellY[idx], r.cellU[idx], r.cellV[idx])
				if cr != lastR || cg != lastG || cb != lastB {
					writeColor(&r.sb, cr, cg, cb)
					lastR, lastG, lastB = cr, cg, cb
				}
			}
			r.sb.WriteRune(r.ramp[r.lut[r.cellY[idx]]])
		}
		r.sb.WriteByte('\n')
	}
	if r.opts.Color {
		r.sb.WriteString("\033[0m") // reset so colors don't bleed past the frame
	}
	return r.sb.String()
}

// yuvToRGB converts BT.601 YCbCr to clamped 8-bit RGB using integer math.
func yuvToRGB(y, u, v int) (int, int, int) {
	c := y - 16
	d := u - 128
	e := v - 128
	r := (298*c + 409*e + 128) >> 8
	g := (298*c - 100*d - 208*e + 128) >> 8
	b := (298*c + 516*d + 128) >> 8
	return clamp8(r), clamp8(g), clamp8(b)
}

func clamp8(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// writeColor appends a 24-bit ANSI foreground escape without allocating.
func writeColor(sb *strings.Builder, r, g, b int) {
	sb.WriteString("\033[38;2;")
	writeUint8(sb, r)
	sb.WriteByte(';')
	writeUint8(sb, g)
	sb.WriteByte(';')
	writeUint8(sb, b)
	sb.WriteByte('m')
}

// writeUint8 writes a 0–255 integer as decimal digits.
func writeUint8(sb *strings.Builder, v int) {
	if v >= 100 {
		sb.WriteByte(byte('0' + v/100))
		v %= 100
		sb.WriteByte(byte('0' + v/10))
		sb.WriteByte(byte('0' + v%10))
		return
	}
	if v >= 10 {
		sb.WriteByte(byte('0' + v/10))
		sb.WriteByte(byte('0' + v%10))
		return
	}
	sb.WriteByte(byte('0' + v))
}
