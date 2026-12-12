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

type sourceKey struct{}

// Source is scoped to a single calculation for a verified URL. Compressed
// data may be reused, but decoding must reserve pixels on every invocation.
type Source struct {
	URL  string
	Data []byte
}

func WithSource(ctx context.Context, source *Source) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

func SourceFor(ctx context.Context, url string) *Source {
	if s, ok := ctx.Value(sourceKey{}).(*Source); ok && s.URL == url {
		return s
	}
	return nil
}

// DecodeLimitedContext checks dimensions and waits for processing capacity
// before allocating decoded pixels. Compressed data is bounded separately.
func DecodeLimitedContext(ctx context.Context, r io.Reader) (image.Image, string, error) {
	return DecodeSource(ctx, r, nil)
}

func DecodeSource(ctx context.Context, r io.Reader, source *Source) (image.Image, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	const maxBytes = 16 << 20
	const maxPixels = 20_000_000
	stages := imagetiming.From(ctx)
	started := time.Now()
	var data []byte
	var err error
	if source != nil && source.Data != nil {
		data = source.Data
	} else {
		data, err = io.ReadAll(io.LimitReader(r, maxBytes+1))
	}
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
	img, format, err := Decode(bytes.NewReader(data))
	if err == nil && source != nil {
		source.Data = data
	}
	return img, format, err
}
