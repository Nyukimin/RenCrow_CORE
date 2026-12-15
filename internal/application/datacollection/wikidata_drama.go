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

// WikidataDrama is an explicit series-level CC0 preview. It never resolves
// people, activates an owner queue, downloads stories, or infers episode dates.
type WikidataDrama struct{ Fetcher wg.FetchProvider }

// WikidataDramaSpec covers completed Japanese drama series, not TV schedules.
func WikidataDramaSpec(id string) Spec {
	return Spec{Owner: "preview", Dataset: "drama.wikidata.cc0.v1/" + id, Targets: []string{id},
		Required: []string{"qid", "revision", "label_ja", "instance_of", "genre", "country", "start_date", "end_date", "episode_count"},
		Hosts:    []string{"www.wikidata.org"}}
}

var episodeAmount = regexp.MustCompile(`^\+[1-9][0-9]{0,5}$`)

// Reject competing dates, imprecise counts and qualified (e.g. season-only)
// values. A single statement about the whole series is required here.
func seriesScalar(item wdFilmItem, prop string) (string, int, error) {
	index := -1
	var value string
	for n, stmt := range item.Claims[prop] {
		if !stmt.active() {
			continue
		}
		s := stmt.Mainsnak
		if index != -1 || len(stmt.Qualifiers) != 0 || s.Property != prop || s.SnakType != "value" {
			return "", -1, fmt.Errorf("ambiguous series fact")
		}
		index = n
		if prop == "P1113" {
			var q struct {
				Amount, Unit           string
				LowerBound, UpperBound *string
			}
			if s.DataValue.Type != "quantity" || json.Unmarshal(s.DataValue.Value, &q) != nil || q.Unit != "1" || !episodeAmount.MatchString(q.Amount) || q.LowerBound != nil || q.UpperBound != nil {
				return "", -1, fmt.Errorf("unknown episode count")
			}
			value = q.Amount[1:]
			continue
		}
		var d struct {
			Time, CalendarModel                string
			Precision, Before, After, Timezone int
		}
		if s.DataValue.Type != "time" || json.Unmarshal(s.DataValue.Value, &d) != nil || d.Precision != 11 || d.Before != 0 || d.After != 0 || d.Timezone != 0 || d.CalendarModel != "http://www.wikidata.org/entity/Q1985727" {
			return "", -1, fmt.Errorf("imprecise series date")
		}
		t, e := time.Parse("+2006-01-02T00:00:00Z", d.Time)
		if e != nil || t.Year() < 1 {
			return "", -1, fmt.Errorf("invalid series date")
		}
		value = t.Format(time.DateOnly)
	}
	if index == -1 {
		return "", -1, fmt.Errorf("missing series fact")
	}
	return value, index, nil
}

// Fetch reads exactly one approved EntityData item, preserving source revision
// and field pointers. Series dates and episode count are not episode records.
func (d WikidataDrama) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if d.Fetcher == nil || len(s.Targets) != 1 || !filmQID.MatchString(s.Targets[0]) || !reflect.DeepEqual(s, WikidataDramaSpec(s.Targets[0])) {
		return nil, fmt.Errorf("one explicit series QID required for preview")
	}
	id := s.Targets[0]
	endpoint := "https://www.wikidata.org/wiki/Special:EntityData/" + id + ".json"
	const max = 1024 * 1024
	a, e := d.Fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: max})
	if e != nil {
		return nil, e
	}
	mt, _, err := mime.ParseMediaType(a.ContentType)
	if err != nil || mt != "application/json" || a.StatusCode != 200 || a.FinalURL != endpoint || len(a.Redirects) != 0 || a.FetchedAt.IsZero() || len(a.Body) > max || !utf8.Valid(a.Body) {
		return nil, fmt.Errorf("rejected series response (HTTP %d)", a.StatusCode)
	}
	var response struct{ Entities map[string]wdFilmItem }
	if json.Unmarshal(a.Body, &response) != nil || len(response.Entities) != 1 {
		return nil, fmt.Errorf("invalid entity response")
	}
	v := response.Entities[id]
	if v.ID != id || v.Type != "item" || v.LastRevID <= 0 || v.Labels.Ja.Language != "ja" || strings.TrimSpace(v.Labels.Ja.Value) == "" {
		return nil, fmt.Errorf("unproven series identity or Japanese label")
	}
	fact := func(value, locator string) Fact {
		return Fact{Value: value, URL: endpoint, Locator: "/entities/" + id + locator, Method: "direct"}
	}
	fields := map[string]Fact{
		"qid": fact(id, "/id"), "label_ja": fact(v.Labels.Ja.Value, "/labels/ja/value"),
		"revision": fact(strconv.FormatInt(v.LastRevID, 10), "/lastrevid"),
	}
	for _, k := range []struct{ name, prop, qid string }{{"instance_of", "P31", "Q5398426"}, {"genre", "P136", "Q1366112"}, {"country", "P495", "Q17"}} {
		n := v.match(k.prop, k.qid)
		if n < 0 {
			return nil, fmt.Errorf("not a verified Japanese drama series")
		}
		fields[k.name] = fact(k.qid, fmt.Sprintf("/claims/%s/%d/mainsnak/datavalue/value/id", k.prop, n))
	}
	for _, k := range []struct{ name, prop, part string }{{"start_date", "P580", "time"}, {"end_date", "P582", "time"}, {"episode_count", "P1113", "amount"}} {
		val, n, err := seriesScalar(v, k.prop)
		if err != nil {
			return nil, err
		}
		fields[k.name] = fact(val, fmt.Sprintf("/claims/%s/%d/mainsnak/datavalue/value/%s", k.prop, n, k.part))
	}
	if fields["start_date"].Value > fields["end_date"].Value {
		return nil, fmt.Errorf("series dates reversed")
	}
	return []Record{{ID: id, At: a.FetchedAt.UTC(), Fields: fields}}, nil
}
