// Package imagetiming carries stage durations for one synchronous SDK job.
package imagetiming

import (
	"context"
	"time"
)

type Stages struct {
	Fetch, Read, PixelWait, Decode, Encode time.Duration
}

type key struct{}

func With(ctx context.Context, stages *Stages) context.Context {
	return context.WithValue(ctx, key{}, stages)
}

func From(ctx context.Context) *Stages {
	stages, _ := ctx.Value(key{}).(*Stages)
	return stages
}
