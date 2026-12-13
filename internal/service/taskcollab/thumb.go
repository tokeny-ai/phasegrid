package taskcollab

import (
	"bytes"
	"context"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
)

const (
	// MaxThumbDimension caps thumbnail width and height in pixels (D09 §4.2).
	MaxThumbDimension = 320
	maxDecodeDim      = 12000
	// maxThumbSourcePixels bounds decode memory per thumbnail: 8 MP is at most 32 MB as RGBA
	// (less for JPEG YCbCr or paletted images). Larger images are stored without a thumbnail.
	maxThumbSourcePixels = 8_000_000
	// maxConcurrentThumbs bounds how many images are decoded at once across all uploads.
	maxConcurrentThumbs = 2
)

var thumbSem = make(chan struct{}, maxConcurrentThumbs)

// GenerateThumbnail decodes PNG/JPEG/GIF images using Go stdlib only and downscales them to fit
// within a 320px box via bilinear resampling. WebP and non-raster files intentionally skip thumbnails.
// src is rewound and read twice (header, then pixels); images above 8 MP are rejected from the
// header alone, before any pixel memory is allocated.
func GenerateThumbnail(ctx context.Context, mimeType string, src io.ReadSeeker) (thumb []byte, ext string, outMime string, ok bool) {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif":
	default:
		return nil, "", "", false
	}

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, "", "", false
	}
	cfg, _, err := image.DecodeConfig(src)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, "", "", false
	}
	if cfg.Width > maxDecodeDim || cfg.Height > maxDecodeDim || int64(cfg.Width)*int64(cfg.Height) > maxThumbSourcePixels {
		return nil, "", "", false
	}

	select {
	case thumbSem <- struct{}{}:
	case <-ctx.Done():
		return nil, "", "", false
	}
	defer func() { <-thumbSem }()

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, "", "", false
	}
	img, _, err := image.Decode(src)
	if err != nil {
		return nil, "", "", false
	}
	dstW, dstH := fitBox(cfg.Width, cfg.Height, MaxThumbDimension)
	resized := resizeBilinear(img, dstW, dstH)

	var buf bytes.Buffer
	if mimeType == "image/jpeg" {
		if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 82}); err != nil {
			return nil, "", "", false
		}
		return buf.Bytes(), ".jpg", "image/jpeg", true
	}
	if err := png.Encode(&buf, resized); err != nil {
		return nil, "", "", false
	}
	return buf.Bytes(), ".png", "image/png", true
}

func fitBox(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return max(1, w), max(1, h)
	}
	scale := float64(maxDim) / float64(max(w, h))
	dstW := max(1, int(math.Round(float64(w)*scale)))
	dstH := max(1, int(math.Round(float64(h)*scale)))
	return dstW, dstH
}

// nrgbaSampler returns a non-premultiplied 8-bit pixel reader over src. Common decoder outputs are
// read straight from their pixel buffers, so downscaling never materializes a full-size copy.
func nrgbaSampler(src image.Image) func(x, y int) color.NRGBA {
	switch img := src.(type) {
	case *image.NRGBA:
		return func(x, y int) color.NRGBA {
			o := img.PixOffset(x, y)
			p := img.Pix[o : o+4 : o+4]
			return color.NRGBA{R: p[0], G: p[1], B: p[2], A: p[3]}
		}
	case *image.RGBA:
		return func(x, y int) color.NRGBA {
			o := img.PixOffset(x, y)
			p := img.Pix[o : o+4 : o+4]
			a := p[3]
			switch a {
			case 0xff:
				return color.NRGBA{R: p[0], G: p[1], B: p[2], A: a}
			case 0:
				return color.NRGBA{}
			}
			unpremul := func(c uint8) uint8 { return uint8(uint16(c) * 0xff / uint16(a)) }
			return color.NRGBA{R: unpremul(p[0]), G: unpremul(p[1]), B: unpremul(p[2]), A: a}
		}
	case *image.YCbCr:
		return func(x, y int) color.NRGBA {
			yi := img.YOffset(x, y)
			ci := img.COffset(x, y)
			r, g, b := color.YCbCrToRGB(img.Y[yi], img.Cb[ci], img.Cr[ci])
			return color.NRGBA{R: r, G: g, B: b, A: 0xff}
		}
	case *image.Gray:
		return func(x, y int) color.NRGBA {
			v := img.Pix[img.PixOffset(x, y)]
			return color.NRGBA{R: v, G: v, B: v, A: 0xff}
		}
	case *image.Paletted:
		palette := make([]color.NRGBA, len(img.Palette))
		for i, c := range img.Palette {
			palette[i] = color.NRGBAModel.Convert(c).(color.NRGBA)
		}
		return func(x, y int) color.NRGBA {
			idx := int(img.Pix[img.PixOffset(x, y)])
			if idx >= len(palette) {
				return color.NRGBA{}
			}
			return palette[idx]
		}
	default:
		return func(x, y int) color.NRGBA {
			return color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
		}
	}
}

func resizeBilinear(src image.Image, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW <= 0 || srcH <= 0 {
		return dst
	}

	at := nrgbaSampler(src)
	xScale := float64(srcW) / float64(dstW)
	yScale := float64(srcH) / float64(dstH)

	for y := range dstH {
		sy := (float64(y)+0.5)*yScale - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := min(y0+1, srcH-1)
		wy := sy - float64(y0)
		wy0 := 1.0 - wy

		for x := range dstW {
			sx := (float64(x)+0.5)*xScale - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := min(x0+1, srcW-1)
			wx := sx - float64(x0)
			wx0 := 1.0 - wx

			c00 := at(sb.Min.X+x0, sb.Min.Y+y0)
			c10 := at(sb.Min.X+x1, sb.Min.Y+y0)
			c01 := at(sb.Min.X+x0, sb.Min.Y+y1)
			c11 := at(sb.Min.X+x1, sb.Min.Y+y1)

			w00 := wx0 * wy0
			w10 := wx * wy0
			w01 := wx0 * wy
			w11 := wx * wy

			blend := func(v00, v10, v01, v11 uint8) uint8 {
				val := float64(v00)*w00 + float64(v10)*w10 + float64(v01)*w01 + float64(v11)*w11
				if val < 0 {
					val = 0
				} else if val > 255 {
					val = 255
				}
				return uint8(math.Round(val))
			}
			doff := dst.PixOffset(x, y)
			dst.Pix[doff+0] = blend(c00.R, c10.R, c01.R, c11.R)
			dst.Pix[doff+1] = blend(c00.G, c10.G, c01.G, c11.G)
			dst.Pix[doff+2] = blend(c00.B, c10.B, c01.B, c11.B)
			dst.Pix[doff+3] = blend(c00.A, c10.A, c01.A, c11.A)
		}
	}
	return dst
}
