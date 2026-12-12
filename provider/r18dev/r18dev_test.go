package r18dev

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T, lookup func(string) (int, string)) *R18Dev {
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "r18.dev", r.URL.Host)
		status, body := lookup(r.URL.Path)
		return &http.Response{Request: r, StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return &R18Dev{scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese, scraper.WithTransport(transport))}
}

func TestDVDIndexAndCombinedMetadata(t *testing.T) {
	const homepage = "https://r18.dev/videos/vod/movies/detail/-/id=h_1092arbb00014/"
	p := fixture(t, func(path string) (int, string) {
		switch path {
		case detailPath + "dvd_id=ARBB-014/json":
			return 200, `{"content_id":"h_1092arbb00014","title":"Index","images":{"jacket_image":{"large2":"https://example.test/full"}}}`
		case detailPath + "combined=h_1092arbb00014/json":
			return 200, `{"content_id":"h_1092arbb00014","dvd_id":"ARBB-014","title_ja":"作品","title_en":"Title","comment_en":"Summary",
				"release_date":"2025-02-01","runtime_mins":110,"maker_name_ja":"制作","label_name_en":"Label","series_name_ja":"シリーズ",
				"actresses":[{"name_kanji":"俳優","name_romaji":"Name"},{"name_kana":"カナ"}],"actors":[{"name_romaji":"Actor"}],"directors":[{"name_kanji":"監督"}],
				"categories":[{"name_ja":"分類","name_en":"Category"},{"name_en":"Drama"}],"jacket_full_url":"https://example.test/full","jacket_thumb_url":"https://example.test/thumb",
				"sample_url":"https://example.test/sample","gallery":[{"image_full":"one","image_thumb":"small"},{},{"image_thumb":"two"}]}`
		}
		t.Fatalf("unexpected route %s", path)
		return 404, ""
	})
	for _, keyword := range []string{"arbb014", "ARBB-014", "ARBB_014"} {
		results, err := p.SearchMovie(keyword)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.True(t, results[0].IsValid())
		require.Equal(t, homepage, results[0].Homepage)
		require.Equal(t, "ARBB-014", results[0].Number)
		require.Equal(t, "https://example.test/full", results[0].CoverURL)
	}
	info, err := p.GetMovieInfoByURL(homepage + "?lang=en")
	require.NoError(t, err)
	require.True(t, info.IsValid())
	require.Equal(t, Name, info.Provider)
	require.Equal(t, "ARBB-014", info.Number)
	require.Equal(t, homepage, info.Homepage)
	require.Equal(t, "作品", info.Title)
	require.Equal(t, "Summary", info.Summary)
	require.Equal(t, "2025-02-01", time.Time(info.ReleaseDate).Format(time.DateOnly))
	require.Equal(t, 110, info.Runtime)
	require.Equal(t, "制作", info.Maker)
	require.Equal(t, "Label", info.Label)
	require.Equal(t, "シリーズ", info.Series)
	require.Equal(t, "監督", info.Director)
	require.Equal(t, []string{"俳優", "カナ", "Actor"}, []string(info.Actors))
	require.Equal(t, []string{"分類", "Drama"}, []string(info.Genres))
	require.Equal(t, []string{"one", "two"}, []string(info.PreviewImages))
	require.Equal(t, "https://example.test/thumb", info.ThumbURL)
	require.Equal(t, "https://example.test/full", info.CoverURL)
	require.Equal(t, "https://example.test/sample", info.PreviewVideoURL)
}

func TestMissingAndInvalidRecords(t *testing.T) {
	p := fixture(t, func(path string) (int, string) {
		switch path {
		case detailPath + "dvd_id=ABC-123/json":
			return 404, "not found"
		case detailPath + "combined=other/json":
			return 200, `{"content_id":"wrong"}`
		case detailPath + "combined=broken/json":
			return 200, "<html>"
		}
		t.Fatalf("unexpected route %s", path)
		return 500, ""
	})
	_, err := p.SearchMovie("ABC-123")
	require.ErrorIs(t, err, provider.ErrInfoNotFound)
	for _, keyword := range []string{"FC2-123456", "FC2123456", "HEYZO-1234", "123456-123"} {
		require.Empty(t, p.NormalizeMovieKeyword(keyword))
	}
	_, err = p.GetMovieInfoByID("other")
	require.ErrorIs(t, err, provider.ErrIncompleteMetadata)
	_, err = p.GetMovieInfoByID("broken")
	require.Error(t, err)
	require.NotErrorIs(t, err, provider.ErrInfoNotFound)
	_, err = p.GetMovieInfoByURL("https://r18.dev/videos/vod/movies/detail/-/id=/")
	require.ErrorIs(t, err, provider.ErrInvalidURL)
}
