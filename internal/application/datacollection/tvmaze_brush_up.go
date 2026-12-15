package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"reflect"
	"strconv"
	"time"
	"unicode/utf8"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	tvmazeEpisodes  = "https://api.tvmaze.com/shows/67489/episodes"
	tvmazeShow      = "https://www.tvmaze.com/shows/67489/brush-up-life"
	tvmazeLicensing = "https://www.tvmaze.com/api#licensing"
	bySa4           = "https://creativecommons.org/licenses/by-sa/4.0/"
	firstEpisode    = 2505179
)

// TVmazeBrushUp is limited to the one verified CC BY-SA episode list. Use
// the anonymous no-redirect fetcher. This is not a Hobby Graph owner adapter.
type TVmazeBrushUp struct{ Fetcher wg.FetchProvider }

// TVmazeBrushUpSpec segregates share-alike data from CC0 and requires license
// and credit on every record, even if consumed separately from the dataset.
func TVmazeBrushUpSpec() Spec {
	ids := make([]string, len(brushUpAirDates))
	for i := range ids {
		ids[i] = strconv.Itoa(firstEpisode + i)
	}
	return Spec{Owner: "preview", Dataset: "drama.tvmaze.cc-by-sa-4.0.v1/67489/1", Targets: ids,
		Required: []string{"show_id", "episode_id", "season_number", "episode_number", "original_airdate", "attribution", "attribution_url", "license", "license_url", "reuse_notice"},
		Hosts:    []string{"api.tvmaze.com", "www.tvmaze.com"}}
}

// A fixed verification set, independently checked against the original first
// broadcast date of episodes 01–09 and the finale (story/index.html) at
// https://www.ntv.co.jp/brushup-life/story/. Never fetch broadcaster pages as
// part of this intake, infer an original broadcast from a stream/re-air, or
// infer missing dates from a presumed weekly schedule.
var brushUpAirDates = [...]string{
	"2023-01-08", "2023-01-15", "2023-01-22", "2023-01-29", "2023-02-05",
	"2023-02-12", "2023-02-19", "2023-02-26", "2023-03-05", "2023-03-12",
}

type tvmazeBrushUpEpisode struct {
	ID, Season, Number int
	Type, Airdate      string
	Links              struct {
		Show, Self struct{ Href string }
	} `json:"_links"`
}

// Fetch makes one bounded public GET. Refuse unexpected, partial or changed
// sets before returning any data. Never retain titles, synopsis or media.
func (a TVmazeBrushUp) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if a.Fetcher == nil || !reflect.DeepEqual(s, TVmazeBrushUpSpec()) {
		return nil, fmt.Errorf("explicit, attributed TVmaze preview contract required")
	}
	const max = 64 * 1024
	r, e := a.Fetcher.Fetch(ctx, tvmazeEpisodes, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: max})
	if e != nil {
		return nil, e
	}
	mt, _, err := mime.ParseMediaType(r.ContentType)
	if err != nil || mt != "application/json" || r.StatusCode != 200 || r.FinalURL != tvmazeEpisodes || len(r.Redirects) != 0 || r.FetchedAt.IsZero() || len(r.Body) > max || !utf8.Valid(r.Body) {
		return nil, fmt.Errorf("TVmaze episode response unavailable (HTTP %d)", r.StatusCode)
	}
	var episodes []tvmazeBrushUpEpisode
	if json.Unmarshal(r.Body, &episodes) != nil || len(episodes) != len(brushUpAirDates) {
		return nil, fmt.Errorf("incomplete or invalid TVmaze episode set")
	}
	rows := make([]Record, len(brushUpAirDates))
	legal := func(v string) Fact {
		return Fact{Value: v, URL: tvmazeLicensing, Locator: "#licensing", Method: "direct"}
	}
	for i, ep := range episodes {
		number := ep.Number
		id := strconv.Itoa(ep.ID)
		if number < 1 || number > len(rows) || ep.ID != firstEpisode+number-1 || ep.Season != 1 || ep.Type != "regular" || rows[number-1].ID != "" ||
			ep.Links.Show.Href != "https://api.tvmaze.com/shows/67489" || ep.Links.Self.Href != "https://api.tvmaze.com/episodes/"+id ||
			ep.Airdate != brushUpAirDates[number-1] {
			return nil, fmt.Errorf("TVmaze episode identity or original broadcast date not matched")
		}
		fact := func(v, loc string) Fact {
			return Fact{Value: v, URL: tvmazeEpisodes, Locator: fmt.Sprintf("/%d/%s", i, loc), Method: "official_api"}
		}
		rows[number-1] = Record{ID: id, At: r.FetchedAt.UTC(), Fields: map[string]Fact{
			"episode_id": fact(id, "id"), "episode_number": fact(strconv.Itoa(number), "number"),
			"season_number": fact("1", "season"), "original_airdate": fact(ep.Airdate, "airdate"),
			"show_id":     fact("67489", "_links/show/href"),
			"attribution": legal("TVmaze"), "attribution_url": legal(tvmazeShow),
			"license": legal("CC BY-SA 4.0"), "license_url": legal(bySa4),
			"reuse_notice": legal("Metadata subset extracted from TVmaze; preserve credit and source link; adaptations shared under CC BY-SA 4.0."),
		}}
	}
	return rows, nil
}
