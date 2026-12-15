package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// WikidataFilm collects only the CC0 item fields for an explicitly identified
// pair. No movie_catalog IDs, identity promotion, showtimes or automatic fan-out.
type WikidataFilm struct{ Fetcher wg.FetchProvider }

// WikidataFilmSpec pins both IDs, not a name match or the first search hit.
func WikidataFilmSpec(film, director string) Spec {
	return Spec{Owner: "preview", Dataset: "film.wikidata.cc0.v1/" + film + "/" + director,
		Targets: []string{film, director}, Required: []string{"qid", "label_ja", "instance_of", "revision"}, Hosts: []string{"www.wikidata.org"}}
}

var filmQID = regexp.MustCompile(`^Q[1-9][0-9]{0,14}$`)

type wdFilmSnak struct {
	Property, SnakType string
	DataValue          struct {
		Type  string
		Value json.RawMessage
	}
}
type wdFilmStatement struct {
	Rank       string
	Mainsnak   wdFilmSnak
	Qualifiers map[string][]wdFilmSnak
}
type wdFilmItem struct {
	ID, Type  string
	LastRevID int64
	Labels    struct {
		Ja struct{ Language, Value string }
	}
	Claims map[string][]wdFilmStatement
}

func (s wdFilmSnak) matches(property, qid string) bool {
	var v struct {
		ID     string
		Kind   string `json:"entity-type"`
		Number int64  `json:"numeric-id"`
	}
	return s.Property == property && s.SnakType == "value" && s.DataValue.Type == "wikibase-entityid" &&
		json.Unmarshal(s.DataValue.Value, &v) == nil && v.Kind == "item" && v.ID == qid && "Q"+strconv.FormatInt(v.Number, 10) == qid
}
func (s wdFilmStatement) active() bool { return s.Rank == "normal" || s.Rank == "preferred" }
func (i wdFilmItem) match(prop, id string) int {
	for n, stmt := range i.Claims[prop] {
		if stmt.active() && stmt.Mainsnak.matches(prop, id) {
			return n
		}
	}
	return -1
}

// Never infer a domestic release from the earliest date: that can be a
// festival premiere. Ambiguity requires a more specific source.
func (i wdFilmItem) domesticRelease() (string, int, error) {
	date, index := "", -1
	for n, stmt := range i.Claims["P577"] {
		if !stmt.active() {
			continue
		}
		places := stmt.Qualifiers["P291"]
		if len(places) != 1 || !places[0].matches("P291", "Q17") {
			continue
		}
		s := stmt.Mainsnak
		var d struct {
			Time, CalendarModel                string
			Precision, Before, After, Timezone int
		}
		if s.Property != "P577" || s.SnakType != "value" || s.DataValue.Type != "time" || json.Unmarshal(s.DataValue.Value, &d) != nil ||
			d.Precision != 11 || d.CalendarModel != "http://www.wikidata.org/entity/Q1985727" || d.Before != 0 || d.After != 0 || d.Timezone != 0 {
			return "", -1, fmt.Errorf("unproven Japanese release date")
		}
		t, err := time.Parse("+2006-01-02T00:00:00Z", d.Time)
		if err != nil || t.Year() < 1 || (date != "" && date != t.Format(time.DateOnly)) {
			return "", -1, fmt.Errorf("invalid or ambiguous Japanese release date")
		}
		date, index = t.Format(time.DateOnly), n
	}
	if index < 0 {
		return "", -1, fmt.Errorf("Japanese release date missing")
	}
	return date, index, nil
}

func (f WikidataFilm) item(ctx context.Context, id, kind, director string) (Record, error) {
	endpoint := "https://www.wikidata.org/wiki/Special:EntityData/" + id + ".json"
	const max = 1024 * 1024
	a, err := f.Fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: max})
	if err != nil {
		return Record{}, err
	}
	mt, _, parseErr := mime.ParseMediaType(a.ContentType)
	if a.StatusCode != 200 || a.FinalURL != endpoint || len(a.Redirects) != 0 || a.FetchedAt.IsZero() || parseErr != nil || mt != "application/json" || len(a.Body) > max || !utf8.Valid(a.Body) {
		return Record{}, fmt.Errorf("Wikidata response rejected (HTTP %d)", a.StatusCode)
	}
	var response struct{ Entities map[string]wdFilmItem }
	if json.Unmarshal(a.Body, &response) != nil || len(response.Entities) != 1 {
		return Record{}, fmt.Errorf("invalid entity response")
	}
	v := response.Entities[id]
	label := v.Labels.Ja
	idx := v.match("P31", kind)
	if v.ID != id || v.Type != "item" || v.LastRevID <= 0 || label.Language != "ja" || strings.TrimSpace(label.Value) == "" || idx < 0 {
		return Record{}, fmt.Errorf("unproven entity identity, type or Japanese label")
	}
	fact := func(value, locator string) Fact {
		return Fact{Value: value, URL: endpoint, Locator: "/entities/" + id + locator, Method: "direct"}
	}
	fields := map[string]Fact{
		"qid": fact(id, "/id"), "label_ja": fact(label.Value, "/labels/ja/value"),
		"instance_of": fact(kind, fmt.Sprintf("/claims/P31/%d/mainsnak/datavalue/value/id", idx)),
		"revision":    fact(strconv.FormatInt(v.LastRevID, 10), "/lastrevid"),
	}
	if director != "" {
		n := v.match("P57", director)
		if n < 0 {
			return Record{}, fmt.Errorf("missing exact director credit")
		}
		date, di, e := v.domesticRelease()
		if e != nil {
			return Record{}, e
		}
		fields["director_qid"] = fact(director, fmt.Sprintf("/claims/P57/%d/mainsnak/datavalue/value/id", n))
		fields["release_date_jp"] = fact(date, fmt.Sprintf("/claims/P577/%d/mainsnak/datavalue/value/time", di))
		fields["release_territory"] = fact("Q17", fmt.Sprintf("/claims/P577/%d/qualifiers/P291/0/datavalue/value/id", di))
	}
	return Record{ID: id, At: a.FetchedAt.UTC(), Fields: fields}, nil
}

// Fetch issues at most two sequential direct requests. Reject before writing
// either item if the type, Japanese date, credit, or associated person fails.
func (f WikidataFilm) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if f.Fetcher == nil || len(s.Targets) != 2 || !filmQID.MatchString(s.Targets[0]) || !filmQID.MatchString(s.Targets[1]) || s.Targets[0] == s.Targets[1] ||
		!reflect.DeepEqual(s, WikidataFilmSpec(s.Targets[0], s.Targets[1])) {
		return nil, fmt.Errorf("explicit film and director QIDs required for preview")
	}
	film, err := f.item(ctx, s.Targets[0], "Q11424", s.Targets[1])
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	person, err := f.item(ctx, s.Targets[1], "Q5", "")
	if err != nil {
		return nil, err
	}
	return []Record{film, person}, nil
}
