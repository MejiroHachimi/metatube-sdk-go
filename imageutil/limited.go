package imageutil

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"time"

	"github.com/metatube-community/metatube-sdk-go/internal/imagetiming"
)

// DecodeLimited bounds both compressed bytes and decoded pixel count before allocation.
func DecodeLimited(r io.Reader) (image.Image, string, error) {
	return DecodeLimitedContext(context.Background(), r)
}

// DecodeLimitedContext checks dimensions and waits for processing capacity
// before allocating decoded pixels. Compressed data is bounded separately.
func DecodeLimitedContext(ctx context.Context, r io.Reader) (image.Image, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	const maxBytes = 16 << 20
	const maxPixels = 20_000_000
	stages := imagetiming.From(ctx)
	started := time.Now()
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if stages != nil {
		stages.Read = time.Since(started)
	}
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxBytes {
		return nil, "", fmt.Errorf("image exceeds 16 MiB")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, "", fmt.Errorf("image exceeds pixel limit")
	}
	started = time.Now()
	err = reservePixels(ctx, int64(cfg.Width)*int64(cfg.Height))
	if stages != nil {
		stages.PixelWait = time.Since(started)
	}
	if err != nil {
		return nil, "", err
	}
	if stages != nil {
		started = time.Now()
		defer func() { stages.Decode = time.Since(started) }()
	}
	return Decode(bytes.NewReader(data))
}
