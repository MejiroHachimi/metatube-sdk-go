package r18dev

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gocolly/colly/v2"
	"golang.org/x/text/language"

	"github.com/metatube-community/metatube-sdk-go/common/number"
	"github.com/metatube-community/metatube-sdk-go/common/parser"
	"github.com/metatube-community/metatube-sdk-go/model"
	"github.com/metatube-community/metatube-sdk-go/provider"
	"github.com/metatube-community/metatube-sdk-go/provider/internal/scraper"
)

const (
	Name       = "R18Dev"
	Priority   = 1002
	baseURL    = "https://r18.dev"
	detailPath = "/videos/vod/movies/detail/-/"
)

var (
	_ provider.MovieProvider = (*R18Dev)(nil)
	_ provider.MovieSearcher = (*R18Dev)(nil)

	contentID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]*$")
	dvdNumber = regexp.MustCompile("(?i)^([a-z]+)[-_]?([0-9]+)$")
)

func init() { provider.Register(Name, New) }

type R18Dev struct{ *scraper.Scraper }

func New() *R18Dev {
	return &R18Dev{scraper.NewDefaultScraper(Name, baseURL, Priority, language.Japanese)}
}

func (p *R18Dev) NormalizeMovieID(id string) string {
	id = strings.ToLower(id)
	if !contentID.MatchString(id) {
		return ""
	}
	return id
}

func (p *R18Dev) ParseMovieIDFromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Hostname(), p.URL().Hostname()) {
		return "", provider.ErrInvalidURL
	}
	id, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), detailPath+"id=")
	id = p.NormalizeMovieID(id)
	if !ok || id == "" {
		return "", provider.ErrInvalidURL
	}
	return id, nil
}

func (p *R18Dev) GetMovieInfoByURL(raw string) (*model.MovieInfo, error) {
	id, err := p.ParseMovieIDFromURL(raw)
	if err != nil {
		return nil, err
	}
	return p.GetMovieInfoByID(id)
}

func (p *R18Dev) get(key string, out any) error {
	c := p.ClonedCollector()
	var decodeErr error
	c.OnResponse(func(r *colly.Response) {
		decodeErr = json.Unmarshal(r.Body, out)
	})
	c.OnError(func(r *colly.Response, err error) {
		if r.StatusCode == http.StatusNotFound {
			decodeErr = provider.ErrInfoNotFound
		}
	})
	if err := c.Visit(baseURL + detailPath + key + "/json"); err != nil && decodeErr == nil {
		return err
	}
	return decodeErr
}

func (p *R18Dev) NormalizeMovieKeyword(keyword string) string {
	m := dvdNumber.FindStringSubmatch(keyword)
	if m == nil || number.IsFC2(keyword) || strings.EqualFold(m[1], "HEYZO") {
		return ""
	}
	return strings.ToUpper(m[1]) + "-" + m[2]
}

// The DVD index resolves publisher-specific content IDs. Do not derive an ID
// by padding the number: the prefix and padding vary by publisher.
func (p *R18Dev) SearchMovie(keyword string) ([]*model.MovieSearchResult, error) {
	number := p.NormalizeMovieKeyword(keyword)
	if number == "" {
		return nil, provider.ErrInvalidKeyword
	}
	var hit struct {
		ID          string `json:"content_id"`
		Title       string `json:"title"`
		ReleaseDate string `json:"release_date"`
		Images      struct {
			Jacket struct {
				Large string `json:"large2"`
			} `json:"jacket_image"`
		} `json:"images"`
	}
	if err := p.get("dvd_id="+number, &hit); err != nil {
		return nil, err
	}
	id := p.NormalizeMovieID(hit.ID)
	if id == "" {
		return nil, provider.ErrIncompleteMetadata
	}
	if hit.Title == "" {
		info, err := p.GetMovieInfoByID(id)
		if err != nil {
			return nil, err
		}
		return []*model.MovieSearchResult{info.ToSearchResult()}, nil
	}
	return []*model.MovieSearchResult{{
		ID: id, Number: number, Provider: Name, Title: hit.Title,
		Homepage: baseURL + detailPath + "id=" + id + "/", CoverURL: hit.Images.Jacket.Large,
		ReleaseDate: parser.ParseDate(hit.ReleaseDate),
	}}, nil
}

type person struct {
	Kanji  string `json:"name_kanji"`
	Kana   string `json:"name_kana"`
	Romaji string `json:"name_romaji"`
}

func (p person) name() string { return cmp.Or(p.Kanji, p.Kana, p.Romaji) }

type movie struct {
	ID            string   `json:"content_id"`
	Number        string   `json:"dvd_id"`
	Title         string   `json:"title_ja"`
	EnglishTitle  string   `json:"title_en"`
	Summary       string   `json:"comment_en"`
	ReleaseDate   string   `json:"release_date"`
	Runtime       int      `json:"runtime_mins"`
	Maker         string   `json:"maker_name_ja"`
	EnglishMaker  string   `json:"maker_name_en"`
	Label         string   `json:"label_name_ja"`
	EnglishLabel  string   `json:"label_name_en"`
	Series        string   `json:"series_name_ja"`
	EnglishSeries string   `json:"series_name_en"`
	Actresses     []person `json:"actresses"`
	Actors        []person `json:"actors"`
	Directors     []person `json:"directors"`
	Categories    []struct {
		Japanese string `json:"name_ja"`
		English  string `json:"name_en"`
	} `json:"categories"`
	Cover   string `json:"jacket_full_url"`
	Thumb   string `json:"jacket_thumb_url"`
	Sample  string `json:"sample_url"`
	Gallery []struct {
		Full  string `json:"image_full"`
		Thumb string `json:"image_thumb"`
	} `json:"gallery"`
}

func (p *R18Dev) GetMovieInfoByID(id string) (*model.MovieInfo, error) {
	id = p.NormalizeMovieID(id)
	if id == "" {
		return nil, provider.ErrInvalidID
	}
	var m movie
	if err := p.get("combined="+id, &m); err != nil {
		return nil, err
	}
	if m.ID != id {
		return nil, provider.ErrIncompleteMetadata
	}
	info := &model.MovieInfo{
		ID: id, Provider: Name, Number: m.Number, Homepage: baseURL + detailPath + "id=" + id + "/",
		Title: cmp.Or(m.Title, m.EnglishTitle), Summary: m.Summary,
		ReleaseDate: parser.ParseDate(m.ReleaseDate), Runtime: m.Runtime,
		Maker: cmp.Or(m.Maker, m.EnglishMaker), Label: cmp.Or(m.Label, m.EnglishLabel),
		Series: cmp.Or(m.Series, m.EnglishSeries), ThumbURL: m.Thumb, CoverURL: cmp.Or(m.Cover, m.Thumb),
		PreviewVideoURL: m.Sample, Actors: []string{}, Genres: []string{}, PreviewImages: []string{},
	}
	for _, a := range append(m.Actresses, m.Actors...) {
		if name := a.name(); name != "" {
			info.Actors = append(info.Actors, name)
		}
	}
	for _, d := range m.Directors {
		if info.Director = d.name(); info.Director != "" {
			break
		}
	}
	for _, category := range m.Categories {
		if name := cmp.Or(category.Japanese, category.English); name != "" {
			info.Genres = append(info.Genres, name)
		}
	}
	for _, image := range m.Gallery {
		if src := cmp.Or(image.Full, image.Thumb); src != "" {
			info.PreviewImages = append(info.PreviewImages, src)
		}
	}
	return info, nil
}
