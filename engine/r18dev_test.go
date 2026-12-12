package engine

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestR18DevIsHighestDefaultMovieProvider(t *testing.T) {
	e := New(nil)
	p, err := e.GetMovieProviderByURL("https://r18.dev/videos/vod/movies/detail/-/id=h_1092arbb00014/")
	require.NoError(t, err)
	require.Equal(t, "R18Dev", p.Name())
	for _, other := range e.GetMovieProviders() {
		if other.Name() != p.Name() {
			require.Greater(t, p.Priority(), other.Priority(), other.Name())
		}
	}
}
