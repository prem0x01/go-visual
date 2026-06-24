// Package gesture detects a hand in a raw YUYV frame from its skin-tone
// signature and reports the hand's smoothed vertical position. It depends on
// nothing outside the standard library: the chroma (Cb/Cr) bytes already present
// in every macropixel are enough to separate skin from a typical background,
// so no image-processing or ML library is required.
//
// The detector is intentionally simple — it tracks the centroid of all
// skin-coloured samples rather than segmenting individual fingers. For the
// "raise/lower your hand" control this drives, a robust vertical centroid beats
// a fragile finger count.
package gesture

// Detector keeps the temporal state needed to smooth detections across frames.
// A zero Detector is not ready; use New.
type Detector struct {
	emaY  float64 // exponential moving average of the normalized centroid
	valid bool    // emaY holds a real sample yet
}

// Result is one frame's reading.
type Result struct {
	Present bool    // a hand-sized skin region was found this frame
	Y       float64 // smoothed vertical centroid, 0 (top) .. 1 (bottom)
}

// New returns a ready Detector.
func New() *Detector { return &Detector{} }

// Tuning constants. The skin thresholds are the common BT.601 YCbCr skin
// cluster; they tolerate a range of skin tones and lighting while rejecting
// most neutral backgrounds.
const (
	step = 4 // sample every Nth row / macropixel column (speed vs. precision)

	skinYMin  = 40  // ignore near-black pixels (noise in shadow)
	skinCbMin = 77  // Cb (U) lower bound
	skinCbMax = 127 // Cb upper bound
	skinCrMin = 133 // Cr (V) lower bound
	skinCrMax = 173 // Cr upper bound

	minSkinFrac = 0.02 // need at least this fraction of samples to call it a hand
	emaAlpha    = 0.25 // smoothing weight for the newest frame (lower = steadier)
)

// Detect scans frame (YUYV, width×height, stride bytes per row) and returns the
// hand's smoothed vertical position. When no hand is found, Present is false and
// Y holds the last smoothed value so callers can hold steady.
func (d *Detector) Detect(frame []byte, width, height, stride int) Result {
	var sumY, skin, examined int

	for y := 0; y < height; y += step {
		row := y * stride
		// YUYV packs two pixels per 4-byte macropixel: [Y0 Cb Y1 Cr]. Walk one
		// macropixel at a time, sampling every `step`-th one across the row.
		for x := 0; x+1 < width; x += 2 * step {
			base := row + (x/2)*4
			if base+3 >= len(frame) {
				break
			}
			examined++
			luma := int(frame[base])
			cb := int(frame[base+1])
			cr := int(frame[base+3])
			if luma >= skinYMin &&
				cb >= skinCbMin && cb <= skinCbMax &&
				cr >= skinCrMin && cr <= skinCrMax {
				skin++
				sumY += y
			}
		}
	}

	if examined == 0 || skin < int(float64(examined)*minSkinFrac) || skin < 16 {
		return Result{Present: false, Y: d.emaY}
	}

	cy := float64(sumY) / float64(skin) / float64(height)
	if d.valid {
		d.emaY = (1-emaAlpha)*d.emaY + emaAlpha*cy
	} else {
		d.emaY, d.valid = cy, true
	}
	return Result{Present: true, Y: d.emaY}
}
