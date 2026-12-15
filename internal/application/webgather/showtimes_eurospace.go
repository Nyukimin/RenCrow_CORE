package webgather

import (
	"context"
	"fmt"
	"mime"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

const EurospaceScheduleURL = "https://eurospace.co.jp/schedule/"

// EurospaceShowtimes is an on-demand private read, not a collector. Inject
// NewAnonymousNoRedirectFetcher; no external URL, cache, staging or database
// is accepted. The HTML and unselected film rows are discarded after reading.
type EurospaceShowtimes struct{ Fetcher wg.FetchProvider }

// Date means the source's Japanese schedule date, not necessarily the
// calendar date of every screening or its finish. WorkID is the theatre's
// own ID, not a movie_catalog ID; it can disambiguate an exact title.
type ShowtimeQuery struct{ TheatreID, Date, Title, WorkID string }
type Showtime struct {
	Screen                          int
	Title, WorkID, WorkURL, Locator string
	StartsAt                        time.Time
	EndsAt                          *time.Time
}
type ShowtimeResult struct {
	Status, TheatreID, TheatreName, ScheduleDate, SourceURL string
	ObservedAt                                              time.Time
	Shows                                                   []Showtime
}

var (
	euroJST    = time.FixedZone("JST", 9*60*60)
	euroID     = regexp.MustCompile(`^[0-9]{6}$`)
	euroLink   = regexp.MustCompile(`^/works/detail\.php\?w_id=([0-9]{6})$`)
	euroDate   = regexp.MustCompile(`^([0-9]{4})年([0-9]{1,2})月([0-9]{1,2})日（[日月火水木金土]）$`)
	euroScreen = regexp.MustCompile(`^スクリーン([1-9][0-9]?)$`)
	euroClock  = regexp.MustCompile(`^([0-9]{1,2}):([0-9]{2})$`)
)

func (e EurospaceShowtimes) Read(ctx context.Context, q ShowtimeQuery) (ShowtimeResult, error) {
	day, err := time.ParseInLocation(time.DateOnly, q.Date, euroJST)
	q.Title = strings.TrimSpace(q.Title)
	if err != nil || day.Year() < 2000 || q.TheatreID != "eurospace" || len(q.Title) == 0 || len(q.Title) > 512 ||
		(q.WorkID != "" && !euroID.MatchString(q.WorkID)) || e.Fetcher == nil {
		return ShowtimeResult{}, fmt.Errorf("exact Eurospace date and title required")
	}
	const max = 128 * 1024
	a, err := e.Fetcher.Fetch(ctx, EurospaceScheduleURL, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: max})
	if err != nil {
		return ShowtimeResult{}, err
	}
	mt, _, parseErr := mime.ParseMediaType(a.ContentType)
	if parseErr != nil || mt != "text/html" || a.StatusCode != 200 || a.FinalURL != EurospaceScheduleURL || len(a.Redirects) != 0 || a.FetchedAt.IsZero() || len(a.Body) > max || !utf8.Valid(a.Body) {
		return ShowtimeResult{}, fmt.Errorf("Eurospace schedule not available (HTTP %d)", a.StatusCode)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(a.Body)))
	if err != nil || strings.TrimSpace(doc.Find("title").Text()) != "ユーロスペース" {
		return ShowtimeResult{}, fmt.Errorf("Eurospace source page not identified")
	}
	result := ShowtimeResult{Status: "date_not_on_page", TheatreID: "eurospace", TheatreName: "ユーロスペース", ScheduleDate: q.Date, SourceURL: EurospaceScheduleURL, ObservedAt: a.FetchedAt.UTC()}
	days := doc.Find("article").FilterFunction(func(_ int, article *goquery.Selection) bool {
		hs := article.ChildrenFiltered("h3")
		return hs.Length() == 1 && euroDate.MatchString(strings.TrimSpace(hs.Text()))
	})
	if days.Length() == 0 {
		return ShowtimeResult{}, fmt.Errorf("schedule dates absent or layout changed")
	}
	wanted := days.FilterFunction(func(_ int, article *goquery.Selection) bool {
		m := euroDate.FindStringSubmatch(strings.TrimSpace(article.ChildrenFiltered("h3").Text()))
		month, _ := strconv.Atoi(m[2])
		date, _ := strconv.Atoi(m[3])
		return m[1] == day.Format("2006") && month == int(day.Month()) && date == day.Day()
	})
	if wanted.Length() == 0 {
		return result, nil
	}
	if wanted.Length() != 1 {
		return ShowtimeResult{}, fmt.Errorf("schedule date not unique")
	}
	tables := wanted.ChildrenFiltered(".scrolltable")
	if tables.Length() == 0 {
		if wanted.Find("table").Length() != 0 {
			return ShowtimeResult{}, fmt.Errorf("unknown schedule table layout")
		}
		result.Status = "date_unpublished"
		return result, nil
	}
	if tables.Length() > 12 {
		return ShowtimeResult{}, fmt.Errorf("too many theatre screens")
	}
	seenScreens := map[int]bool{}
	ids := map[string]bool{}
	var relevant []Showtime
	events := false
	result.Status = "no_exact_match"
	for _, element := range tables.Nodes {
		screen := screenOf(element)
		if screen == 0 || seenScreens[screen] {
			return ShowtimeResult{}, fmt.Errorf("screen not uniquely identified")
		}
		seenScreens[screen] = true
		t := goquery.NewDocumentFromNode(element).ChildrenFiltered("table")
		parts := t.Find("tr")
		if t.Length() != 1 || parts.Length() != 2 || !parts.Eq(0).HasClass("time") {
			return ShowtimeResult{}, fmt.Errorf("unknown schedule table layout")
		}
		starts := parts.Eq(0).ChildrenFiltered("td")
		films := parts.Eq(1).ChildrenFiltered("td")
		if starts.Length() == 0 || starts.Length() > 24 || starts.Length() != films.Length() {
			return ShowtimeResult{}, fmt.Errorf("schedule start/title columns do not align")
		}
		var previous time.Time
		for i := 0; i < starts.Length(); i++ {
			st, ft := starts.Eq(i), films.Eq(i)
			if st.Is("[colspan],[rowspan]") || ft.Is("[colspan],[rowspan]") {
				return ShowtimeResult{}, fmt.Errorf("merged schedule cells not supported")
			}
			a := ft.ChildrenFiltered("a")
			href, ok := a.Attr("href")
			m := euroLink.FindStringSubmatch(href)
			filmTitle := strings.TrimSpace(a.Text())
			if a.Length() != 1 || !ok || m == nil || filmTitle == "" || len(filmTitle) > 512 {
				return ShowtimeResult{}, fmt.Errorf("film identity not proven")
			}
			start, _, err := euroTime(day, st.Text())
			if err != nil || !start.After(previous) {
				return ShowtimeResult{}, fmt.Errorf("invalid or unordered screening start")
			}
			previous = start
			finish, program, err := euroEnd(day, start, ft.Get(0))
			if err != nil {
				return ShowtimeResult{}, err
			}
			if filmTitle != q.Title || (q.WorkID != "" && q.WorkID != m[1]) {
				continue
			}
			ids[m[1]] = true
			if program {
				events = true
				continue
			}
			relevant = append(relevant, Showtime{Screen: screen, Title: filmTitle, WorkID: m[1], WorkURL: "https://eurospace.co.jp" + href,
				Locator: fmt.Sprintf("%s / screen %d / column %d", q.Date, screen, i+1), StartsAt: start, EndsAt: finish})
		}
	}
	if len(ids) > 1 {
		result.Status = "ambiguous_work"
		return result, nil
	}
	if events {
		result.Status = "program_not_resolved"
		return result, nil
	}
	if len(relevant) == 0 {
		return result, nil
	}
	sort.SliceStable(relevant, func(i, j int) bool { return relevant[i].StartsAt.Before(relevant[j].StartsAt) })
	result.Status = "verified"
	result.Shows = relevant
	return result, nil
}

func screenOf(el *html.Node) int {
	for n := el.PrevSibling; n != nil; n = n.PrevSibling {
		if n.Type == html.CommentNode || (n.Type == html.TextNode && strings.TrimSpace(n.Data) == "") {
			continue
		}
		if n.Type != html.TextNode {
			return 0
		}
		m := euroScreen.FindStringSubmatch(strings.TrimSpace(n.Data))
		if m == nil {
			return 0
		}
		screen, _ := strconv.Atoi(m[1])
		return screen
	}
	return 0
}

func euroTime(day time.Time, s string) (time.Time, int, error) {
	s = strings.Map(func(r rune) rune {
		if r >= '０' && r <= '９' {
			return r - '０' + '0'
		}
		if r == '：' {
			return ':'
		}
		return r
	}, strings.TrimSpace(s))
	m := euroClock.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, 0, fmt.Errorf("unrecognized showtime")
	}
	hour, _ := strconv.Atoi(m[1])
	minute, _ := strconv.Atoi(m[2])
	if hour > 29 || minute > 59 {
		return time.Time{}, 0, fmt.Errorf("unrecognized showtime")
	}
	return day.Add(time.Duration(hour*60+minute) * time.Minute), hour, nil
}

func euroEnd(day, start time.Time, cell *html.Node) (*time.Time, bool, error) {
	// The heading row supplies only starts. The film cell can contain an end
	// marker, subtitles, previews and subgroup titles; never use runtime or
	// any arbitrary nearby clock as evidence of a screening end.
	var finish *time.Time
	program := false
	for n := cell.FirstChild; n != nil; n = n.NextSibling {
		if n.Type != html.TextNode {
			continue
		}
		text := strings.TrimSpace(n.Data)
		if strings.HasPrefix(text, "『") {
			program = true
			continue
		}
		marker := strings.TrimLeft(text, "〜～~")
		if marker == text {
			continue
		}
		if finish != nil {
			return nil, false, fmt.Errorf("multiple screening ends")
		}
		marker = strings.TrimSpace(marker)
		next := strings.HasPrefix(marker, "翌")
		end, h, err := euroTime(day, strings.TrimSpace(strings.TrimPrefix(marker, "翌")))
		if err != nil || (next && h >= 24) {
			return nil, false, fmt.Errorf("invalid screening end")
		}
		if next || (end.Before(start) && start.Sub(day) >= 20*time.Hour && h < 6) {
			end = end.AddDate(0, 0, 1)
		}
		if !end.After(start) || end.Sub(start) > 8*time.Hour {
			return nil, false, fmt.Errorf("screening end cannot be placed reliably")
		}
		finish = &end
	}
	return finish, program, nil
}
