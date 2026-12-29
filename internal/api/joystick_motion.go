package api

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"math"
	"time"
)

// The JPEGs are complete, uncropped 960x540 previews from JoystickPreview.
// A wide fine step is normally subpixel and cannot establish a direction.
func (j joystickState) expectedShift(horizontal bool, degrees float64) float64 {
	size, fov := 960., j.FovX
	if !horizontal {
		size, fov = 540, j.FovY
	}
	if j.Wide {
		if j.TeleRect == nil {
			return 0
		}
		if horizontal {
			size *= j.TeleRect.Width
		} else {
			size *= j.TeleRect.Height
		}
	}
	if fov <= 0 {
		return 0
	}
	return size * math.Tan(math.Abs(degrees)*math.Pi/180) / (2 * math.Tan(fov*math.Pi/360))
}

func previewLuma(frame []byte) *image.Gray {
	img, err := jpeg.Decode(bytes.NewReader(frame))
	if err != nil || img.Bounds() != image.Rect(0, 0, 960, 540) {
		return nil
	}
	switch m := img.(type) {
	case *image.YCbCr:
		return &image.Gray{Pix: m.Y, Stride: m.YStride, Rect: m.Rect}
	case *image.Gray:
		return m
	}
	return nil
}

// Suppress sensor noise before matching normal steps. A five-pixel window
// is smaller than the expected wide displacement. Fine steps use raw luma.
func motionFrame(frame []byte, expected float64) *image.Gray {
	src := previewLuma(frame)
	if src == nil || expected < 5 {
		return src
	}
	dst := image.NewGray(src.Rect)
	var columns [960]int
	for y := range 540 {
		for x := range columns {
			columns[x] += int(src.Pix[y*src.Stride+x])
			if y >= 5 {
				columns[x] -= int(src.Pix[(y-5)*src.Stride+x])
			}
		}
		if y < 4 {
			continue
		}
		sum := 0
		for x, value := range columns {
			sum += value
			if x >= 5 {
				sum -= columns[x-5]
			}
			if x >= 4 {
				dst.Pix[(y-2)*dst.Stride+x-2] = uint8((sum + 12) / 25)
			}
		}
	}
	return dst
}

// Normalized correlation tolerates global exposure changes. Require actual
// contrast in both patches to avoid matching sensor noise in an unlit room.
func patchScore(a, b *image.Gray, x, y, dx, dy int) float64 {
	var sa, sb, aa, bb, ab int64
	const n = 20 * 20
	for row := y - 40; row < y+40; row += 4 {
		i := row*a.Stride + x - 40
		k := (row+dy)*b.Stride + x - 40 + dx
		for col := 0; col < 80; col += 4 {
			u, v := int64(a.Pix[i+col]), int64(b.Pix[k+col])
			sa += u
			sb += v
			aa += u * u
			bb += v * v
			ab += u * v
		}
	}
	va, vb := n*aa-sa*sa, n*bb-sb*sb
	if min(va, vb) < 4*n*n {
		return 0
	}
	return float64(n*ab-sa*sb) / math.Sqrt(float64(va)*float64(vb))
}

// Return signed image displacement (right/down positive). Compare both
// directions AND no motion. Reject repetitive textures and isolated objects.
func sceneShift(a, b *image.Gray, horizontal bool, expected float64) int {
	if a == nil || b == nil || !(expected >= 1.5 && expected <= 155) {
		return 0
	}
	limit := int(math.Ceil(expected * 1.35))
	marginX, marginY := 48, 48
	if horizontal {
		marginX += limit
	} else {
		marginY += limit
	}
	type vote struct{ x, y, shift int }
	var votes []vote
	const cols, rows = 9, 6
	for iy := range rows {
		for ix := range cols {
			x := marginX + (960-2*marginX)*ix/(cols-1)
			y := marginY + (540-2*marginY)*iy/(rows-1)
			best, shift := 0., 0
			var left, right, stationary float64
			for d := -limit; d <= limit; d++ {
				for cross := -1; cross <= 1; cross++ {
					dx, dy := d, cross
					if !horizontal {
						dx, dy = dy, dx
					}
					score := patchScore(a, b, x, y, dx, dy)
					if d == 0 {
						stationary = max(stationary, score)
					}
					if d < 0 {
						left = max(left, score)
					}
					if d > 0 {
						right = max(right, score)
					}
					if score > best {
						best, shift = score, d
					}
				}
			}
			if best < .75 || best-stationary < .025 || math.Abs(left-right) < .04 ||
				math.Abs(math.Abs(float64(shift))-expected) > max(1., expected*.32) {
				continue
			}
			votes = append(votes, vote{ix, iy, shift})
		}
	}
	for _, v := range votes {
		count, spreadX, spreadY := 0, false, false
		for _, other := range votes {
			if v.shift*other.shift > 0 && math.Abs(float64(v.shift-other.shift)) <= max(1., expected*.1) {
				count++
				spreadX = spreadX || other.x != v.x
				spreadY = spreadY || other.y != v.y
			}
		}
		if count >= 4 && count*5 >= len(votes)*4 && spreadX && spreadY {
			return v.shift
		}
	}
	return 0
}

// Wait for two independent post-settle frames from this lens. No further
// movement is requested. Missing frames or inconclusive evidence leave the
// existing manual direction check available.
func (r *landmarkRun) measureShift(ctx context.Context, before []byte, horizontal bool, delta float64) int {
	expected := r.j.expectedShift(horizontal, delta)
	if !(expected >= 1.5 && expected <= 155) {
		return 0
	}
	first := motionFrame(before, expected)
	if first == nil {
		return 0
	}
	after := time.Now().Add(550 * time.Millisecond)
	ctx, cancel := context.WithTimeout(ctx, 2100*time.Millisecond)
	defer cancel()
	prev := 0
	for {
		if waitPlane(ctx, 50*time.Millisecond) != nil {
			return 0
		}
		r.s.planes.mu.Lock()
		at, data := r.stick.frameTime, r.stick.jpeg
		r.s.planes.mu.Unlock()
		if !at.After(after) {
			continue
		}
		after = at
		shift := sceneShift(first, motionFrame(data, expected), horizontal, expected)
		if shift == 0 {
			return 0
		}
		if prev != 0 {
			if shift*prev > 0 && math.Abs(float64(shift-prev)) <= max(1., expected*.1) {
				return shift
			}
			return 0
		}
		prev = shift
	}
}

// The same motors drive both views. Keep a wide direction even if a fine
// telephoto step is too small to measure. A confident contradiction needs
// a fresh wide check, never a guess about a two-pixel image shift.
func (j *joystickState) recordShift(horizontal bool, delta float64, shift int) {
	sign, pixels, fromWide, axis := &j.AzSign, &j.ShiftX, &j.AzFromWide, "horizontal"
	if !horizontal {
		sign, pixels, fromWide, axis = &j.ElSign, &j.ShiftY, &j.ElFromWide, "vertical"
	}
	if !j.Wide && *fromWide && shift == 0 {
		// The wide frame's pixel displacement is not a telephoto measurement.
		*pixels = 0
		return
	}
	if shift != 0 {
		observed := math.Copysign(1, float64(shift)*delta)
		if horizontal {
			observed = -observed
		}
		if *sign == 0 || *sign == observed {
			*sign, *pixels = observed, shift
			return
		}
		*sign, *pixels = 0, 0
		if *fromWide {
			*fromWide = false
			if !j.Wide {
				j.Ask = "recheck"
				return
			}
		}
	}
	if *sign == 0 {
		j.Ask = axis
	}
}
