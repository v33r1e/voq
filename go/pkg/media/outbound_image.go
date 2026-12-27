package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
)

const (
	// DefaultOutboundMaxDimension is the default maximum long-edge pixel dimension for auto-compressed images.
	DefaultOutboundMaxDimension = 1920
	// DefaultOutboundMaxBytes is the default byte threshold above which oversized images are auto-compressed.
	DefaultOutboundMaxBytes = 1536 * 1024 // 1.5 MiB
	// DefaultOutboundJPEGQuality is the default JPEG quality for auto-compressed images.
	DefaultOutboundJPEGQuality = 85
)

// OutboundImageOptions configures outbound image sanitization and auto-compression.
type OutboundImageOptions struct {
	MaxDimension   int
	TargetMaxBytes int
	JPEGQuality    int
}

// DetectAllowedRasterFormat inspects magic bytes and returns ("png"|"jpeg"|"gif"|"webp", mime, ext)
// or an error for SVG, ICO, HTML, executables, or unknown payloads.
func DetectAllowedRasterFormat(data []byte) (format, mimeType, ext string, err error) {
	if len(data) < 12 {
		return "", "", "", errors.New("image payload too small")
	}
	// Reject SVG/XML/HTML explicitly even if embedded
	trimHead := strings.ToLower(strings.TrimSpace(string(data[:min(256, len(data))])))
	if strings.HasPrefix(trimHead, "<svg") || strings.HasPrefix(trimHead, "<?xml") || strings.HasPrefix(trimHead, "<!doctype") || strings.HasPrefix(trimHead, "<html") {
		return "", "", "", errors.New("vector/markup image formats such as SVG are not allowed")
	}
	// PNG: \x89PNG\r\n\x1a\n
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "png", "image/png", ".png", nil
	}
	// JPEG: FF D8 FF
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "jpeg", "image/jpeg", ".jpg", nil
	}
	// GIF87a / GIF89a
	if bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return "gif", "image/gif", ".gif", nil
	}
	// WebP: RIFF....WEBP
	if bytes.HasPrefix(data, []byte("RIFF")) && string(data[8:12]) == "WEBP" {
		return "webp", "image/webp", ".webp", nil
	}
	return "", "", "", errors.New("unsupported or unsafe image format (allowed: PNG, JPEG, GIF, WebP)")
}

func imageHasTransparency(img image.Image) bool {
	b := img.Bounds()
	// Sample grid to avoid expensive full scan on huge images while catching alpha edges/corners
	stepX := max(1, b.Dx()/64)
	stepY := max(1, b.Dy()/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xFFFF {
				return true
			}
		}
	}
	return false
}

func downscaleBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return dst
	}
	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)

	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*scaleY - 0.5
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		fy := sy - float64(y0)
		if y0 < 0 {
			y0 = 0
		}
		if y1 >= srcH {
			y1 = srcH - 1
		}
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*scaleX - 0.5
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			fx := sx - float64(x0)
			if x0 < 0 {
				x0 = 0
			}
			if x1 >= srcW {
				x1 = srcW - 1
			}
			r00, g00, b00, a00 := src.At(sb.Min.X+x0, sb.Min.Y+y0).RGBA()
			r10, g10, b10, a10 := src.At(sb.Min.X+x1, sb.Min.Y+y0).RGBA()
			r01, g01, b01, a01 := src.At(sb.Min.X+x0, sb.Min.Y+y1).RGBA()
			r11, g11, b11, a11 := src.At(sb.Min.X+x1, sb.Min.Y+y1).RGBA()

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			r := uint8((float64(r00)*w00 + float64(r10)*w10 + float64(r01)*w01 + float64(r11)*w11) / 257.0)
			g := uint8((float64(g00)*w00 + float64(g10)*w10 + float64(g01)*w01 + float64(g11)*w11) / 257.0)
			b := uint8((float64(b00)*w00 + float64(b10)*w10 + float64(b01)*w01 + float64(b11)*w11) / 257.0)
			a := uint8((float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11) / 257.0)
			dst.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
		}
	}
	return dst
}

// PrepareOutboundImage validates magic bytes (PNG/JPEG/GIF/WebP only), enforces pre-decode pixel bounds,
// strips EXIF/metadata via clean decode/re-encode (applying EXIF orientation to pixels), and automatically
// downscales and compresses oversized images (such as large uncompressed PNG screenshots).
func PrepareOutboundImage(data []byte, opts OutboundImageOptions) (out []byte, mimeType string, ext string, compressed bool, err error) {
	format, origMime, origExt, err := DetectAllowedRasterFormat(data)
	if err != nil {
		return nil, "", "", false, err
	}

	cfg, _, err := CheckImageBounds(data)
	if err != nil {
		return nil, "", "", false, err
	}

	if opts.MaxDimension <= 0 {
		opts.MaxDimension = DefaultOutboundMaxDimension
	}
	if opts.TargetMaxBytes <= 0 {
		opts.TargetMaxBytes = DefaultOutboundMaxBytes
	}
	if opts.JPEGQuality <= 0 || opts.JPEGQuality > 100 {
		opts.JPEGQuality = DefaultOutboundJPEGQuality
	}

	// Preserve multi-frame animated GIFs via clean GIF re-encode (stripping comment/application extensions).
	if format == "gif" {
		g, gErr := gif.DecodeAll(bytes.NewReader(data))
		if gErr != nil {
			return nil, "", "", false, fmt.Errorf("gif decode failed: %w", gErr)
		}
		if len(g.Image) > MaxAnimationFrames {
			return nil, "", "", false, fmt.Errorf("gif exceeds %d frames", MaxAnimationFrames)
		}
		if len(g.Image) > 1 {
			var buf bytes.Buffer
			if err := gif.EncodeAll(&buf, g); err != nil {
				return nil, "", "", false, fmt.Errorf("gif encode failed: %w", err)
			}
			return buf.Bytes(), "image/gif", ".gif", false, nil
		}
	}

	orientation := GetExifOrientation(data)
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", false, fmt.Errorf("image decode failed: %w", err)
	}
	if orientation != 1 {
		img = ApplyExifOrientation(img, orientation)
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	needsResize := w > opts.MaxDimension || h > opts.MaxDimension
	needsCompress := needsResize || len(data) > opts.TargetMaxBytes

	if needsResize {
		var dstW, dstH int
		if w >= h {
			dstW = opts.MaxDimension
			dstH = max(1, int(math.Round(float64(h)*float64(opts.MaxDimension)/float64(w))))
		} else {
			dstH = opts.MaxDimension
			dstW = max(1, int(math.Round(float64(w)*float64(opts.MaxDimension)/float64(h))))
		}
		img = downscaleBilinear(img, dstW, dstH)
	}

	hasAlpha := imageHasTransparency(img)

	// Re-encode cleanly (this strips all EXIF, GPS, XMP, ICC, and trailing bytes).
	if !needsCompress && (format == "png" || (format == "webp" && hasAlpha)) {
		var pngBuf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&pngBuf, img); err == nil && pngBuf.Len() <= opts.TargetMaxBytes {
			return pngBuf.Bytes(), "image/png", ".png", false, nil
		}
		needsCompress = true
	}

	if hasAlpha && !needsResize {
		var pngBuf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&pngBuf, img); err == nil && pngBuf.Len() <= opts.TargetMaxBytes {
			return pngBuf.Bytes(), "image/png", ".png", needsCompress || pngBuf.Len() < len(data), nil
		}
	}

	// Encode opaque or oversized image as JPEG, stepping quality down if still above TargetMaxBytes.
	qualities := []int{opts.JPEGQuality, 75, 65, 55}
	var best []byte
	for _, q := range qualities {
		if q > opts.JPEGQuality {
			continue
		}
		var jpgBuf bytes.Buffer
		if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, "", "", false, fmt.Errorf("jpeg encode failed: %w", err)
		}
		best = jpgBuf.Bytes()
		if len(best) <= opts.TargetMaxBytes {
			break
		}
	}
	_ = cfg
	_ = origMime
	_ = origExt
	return best, "image/jpeg", ".jpg", needsCompress || len(best) < len(data), nil
}
