package formatworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"path"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

type ImageRenderer struct {
	Driver         storage.Driver
	Policies       map[string]media.FormatPolicy
	MaxPixels      int64
	MaxSourceBytes int64
}

func (r ImageRenderer) Render(ctx context.Context, job media.FormatJobRecord) (media.FormatCompletion, error) {
	if r.Driver == nil {
		return media.FormatCompletion{}, fmt.Errorf("storage driver is required")
	}
	policy, ok := r.Policies[job.Name]
	if !ok {
		return media.FormatCompletion{}, fmt.Errorf("unknown format policy %q", job.Name)
	}

	reader, _, err := r.Driver.GetObject(ctx, job.SourceKey)
	if err != nil {
		return media.FormatCompletion{}, err
	}
	defer reader.Close()

	maxBytes := r.MaxSourceBytes
	if maxBytes <= 0 {
		maxBytes = 100 << 20
	}
	hash := sha256.New()
	raw, err := io.ReadAll(io.MultiReader(io.LimitReader(io.TeeReader(reader, hash), maxBytes+1)))
	if err != nil {
		return media.FormatCompletion{}, err
	}
	if int64(len(raw)) > maxBytes {
		return media.FormatCompletion{}, fmt.Errorf("format source byte limit exceeded")
	}
	srcSHA := hex.EncodeToString(hash.Sum(nil))
	if job.SourceSHA256 != "" && !strings.EqualFold(job.SourceSHA256, srcSHA) {
		return media.FormatCompletion{}, fmt.Errorf("source checksum mismatch")
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return media.FormatCompletion{}, fmt.Errorf("unsupported image source")
	}
	maxPixels := r.MaxPixels
	if maxPixels <= 0 {
		maxPixels = 50_000_000
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return media.FormatCompletion{}, fmt.Errorf("image pixel limit exceeded")
	}
	srcImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return media.FormatCompletion{}, fmt.Errorf("decode image source: %w", err)
	}

	outImg, outW, outH := resizeImageWithFocalPoint(srcImg, policy.Width, policy.Height, policy.Fit, job.FocalX, job.FocalY)

	ext := "png"
	mime := "image/png"
	if policy.Output == "jpeg" || policy.Output == "jpg" {
		ext = "jpg"
		mime = "image/jpeg"
	}
	var outBuf bytes.Buffer
	if err := encodeImage(&outBuf, outImg, ext, policy.Quality); err != nil {
		return media.FormatCompletion{}, err
	}

	vis := storage.VisibilityPublic
	if job.Visibility == string(storage.VisibilityPrivate) {
		vis = storage.VisibilityPrivate
	}
	objUUID := extractObjectUUID(job.SourceKey)
	outputKey := storage.BuildFormatKey(vis, objUUID, job.Name, "."+ext)
	meta, err := r.Driver.PutObject(ctx, outputKey, mime, bytes.NewReader(outBuf.Bytes()), int64(outBuf.Len()))
	if err != nil {
		return media.FormatCompletion{}, err
	}
	return media.FormatCompletion{
		StorageKey:   meta.Key,
		MIMEType:     mime,
		Ext:          "." + ext,
		ByteSize:     int64(outBuf.Len()),
		Width:        outW,
		Height:       outH,
		SourceWidth:  cfg.Width,
		SourceHeight: cfg.Height,
		SourceSHA256: srcSHA,
	}, nil
}

func extractObjectUUID(sourceKey string) string {
	base := path.Base(sourceKey)
	ext := path.Ext(base)
	return strings.TrimSuffix(base, ext)
}

func resizeImageWithFocalPoint(source image.Image, requestedWidth, requestedHeight int, fit string, focalX, focalY float64) (image.Image, int, int) {
	bounds := source.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if requestedWidth <= 0 {
		requestedWidth = sw
	}
	if requestedHeight <= 0 {
		requestedHeight = sh
	}
	sx, sy := float64(requestedWidth)/float64(sw), float64(requestedHeight)/float64(sh)
	scale := sx
	if fit == "cover" {
		if sy > scale {
			scale = sy
		}
	} else if sy < scale {
		scale = sy
	}
	if fit == "inside" && scale > 1 {
		scale = 1
	}
	dw, dh := maxInt(1, int(float64(sw)*scale+0.5)), maxInt(1, int(float64(sh)*scale+0.5))
	scaled := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), source, bounds, draw.Over, nil)
	if fit != "cover" {
		return scaled, dw, dh
	}

	cw, ch := minInt(requestedWidth, dw), minInt(requestedHeight, dh)
	fx := clampFloat(focalX, 0, 1)
	fy := clampFloat(focalY, 0, 1)
	startX := clampInt(int(math.Round(fx*float64(dw)))-cw/2, 0, dw-cw)
	startY := clampInt(int(math.Round(fy*float64(dh)))-ch/2, 0, dh-ch)
	cropped := image.NewRGBA(image.Rect(0, 0, cw, ch))
	draw.Draw(cropped, cropped.Bounds(), scaled, image.Pt(startX, startY), draw.Src)
	return cropped, cw, ch
}

func encodeImage(writer io.Writer, value image.Image, ext string, quality int) error {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "png":
		return (&png.Encoder{CompressionLevel: png.DefaultCompression}).Encode(writer, value)
	case "jpg", "jpeg":
		if quality <= 0 {
			quality = 85
		}
		return jpeg.Encode(writer, value, &jpeg.Options{Quality: quality})
	default:
		return fmt.Errorf("unsupported format output %q", ext)
	}
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func clampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
