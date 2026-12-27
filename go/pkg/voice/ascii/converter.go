// Package ascii converts camera luminance frames into a fixed 80x40 ASCII grid
// (16-char density ramp, Bayer 4x4 ordered dithering, percentile normalization
// with temporal smoothing, gamma 1.5) and provides wire encoding for transport.
package ascii

import (
	"math"
	"sort"
)

const (
	GridW = 96
	GridH = 48
	// SubH is the vertical luminance sample count (character cells are ~1:2 aspect).
	SubH      = GridH * 2
	RampChars = " .,:;=+*xraow%#@"
	Levels    = 16
	Gamma     = 1.5
	CellCount = GridW * GridH
)

var bayer4 = [4][4]float64{
	{0.0 / 16, 8.0 / 16, 2.0 / 16, 10.0 / 16},
	{12.0 / 16, 4.0 / 16, 14.0 / 16, 6.0 / 16},
	{3.0 / 16, 11.0 / 16, 1.0 / 16, 9.0 / 16},
	{15.0 / 16, 7.0 / 16, 13.0 / 16, 5.0 / 16},
}

// Converter converts luminance frames into ASCII grid cell indices (0..Levels-1).
type Converter struct {
	prevLum  []float64
	Dither   bool // default true
	Temporal bool // temporal luminance smoothing, default true
}

func NewConverter() *Converter {
	return &Converter{Dither: true, Temporal: true}
}

// ConvertLuminance takes a GridW x SubH luminance buffer (values 0..1) and
// returns CellCount cell indices (0..Levels-1).
func (c *Converter) ConvertLuminance(lum []float64) []byte {
	out := make([]byte, CellCount)
	if len(lum) < GridW*SubH {
		return out
	}
	lum = lum[:GridW*SubH]

	work := make([]float64, GridW*SubH)
	if c.Temporal && c.prevLum != nil {
		for i, v := range lum {
			work[i] = 0.65*v + 0.35*c.prevLum[i]
		}
	} else {
		copy(work, lum)
	}
	if c.Temporal {
		c.prevLum = append(c.prevLum[:0], lum...)
	}

	sorted := make([]float64, len(work))
	copy(sorted, work)
	sort.Float64s(sorted)
	lo := sorted[int(float64(len(sorted))*0.02)]
	hi := sorted[int(float64(len(sorted))*0.98)]
	if hi-lo < 0.02 {
		hi = lo + 0.02
	}

	idx := make([]byte, GridW*SubH)
	for y := 0; y < SubH; y++ {
		for x := 0; x < GridW; x++ {
			v := (work[y*GridW+x] - lo) / (hi - lo)
			if v < 0 {
				v = 0
			} else if v > 1 {
				v = 1
			}
			v = math.Pow(v, Gamma)
			t := v * float64(Levels-1)
			if c.Dither {
				t += bayer4[y%4][x%4] - 0.5
			}
			iv := int(t + 0.5)
			if iv < 0 {
				iv = 0
			} else if iv > Levels-1 {
				iv = Levels - 1
			}
			idx[y*GridW+x] = byte(iv)
		}
	}

	// Average pairs of sub-rows into one cell (character aspect 1:2).
	for y := 0; y < GridH; y++ {
		for x := 0; x < GridW; x++ {
			a := int(idx[(2*y)*GridW+x])
			b := int(idx[(2*y+1)*GridW+x])
			out[y*GridW+x] = byte((a + b + 1) / 2)
		}
	}
	return out
}

// ConvertYPlane downsamples a camera Y-plane (w x h, rowStride) to the grid and converts.
func (c *Converter) ConvertYPlane(y []byte, w, h, rowStride int) []byte {
	if w <= 0 || h <= 0 || rowStride < w {
		return make([]byte, CellCount)
	}
	lum := make([]float64, GridW*SubH)
	for gy := 0; gy < SubH; gy++ {
		y0 := gy * h / SubH
		y1 := (gy + 1) * h / SubH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for gx := 0; gx < GridW; gx++ {
			x0 := gx * w / GridW
			x1 := (gx + 1) * w / GridW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sum, cnt float64
			for yy := y0; yy < y1 && yy < h; yy++ {
				row := yy * rowStride
				for xx := x0; xx < x1 && xx < w; xx++ {
					sum += float64(y[row+xx])
					cnt++
				}
			}
			if cnt > 0 {
				lum[gy*GridW+gx] = sum / cnt / 255.0
			}
		}
	}
	return c.ConvertLuminance(lum)
}

// Lines renders cell indices as GridH strings of GridW ramp characters.
func Lines(idxs []byte) []string {
	lines := make([]string, GridH)
	for y := 0; y < GridH; y++ {
		row := make([]byte, GridW)
		for x := 0; x < GridW; x++ {
			v := idxs[y*GridW+x]
			if v >= Levels {
				v = Levels - 1
			}
			row[x] = RampChars[v]
		}
		lines[y] = string(row)
	}
	return lines
}

// IndicesFromLines parses rendered lines back to cell indices (desktop JS pushes text).
func IndicesFromLines(lines []string) []byte {
	out := make([]byte, CellCount)
	rev := [256]byte{}
	for i := 0; i < Levels; i++ {
		rev[RampChars[i]] = byte(i)
	}
	for y := 0; y < GridH && y < len(lines); y++ {
		row := []byte(lines[y])
		for x := 0; x < GridW && x < len(row); x++ {
			out[y*GridW+x] = rev[row[x]]
		}
	}
	return out
}

