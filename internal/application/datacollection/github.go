package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const githubHost = "api.github.com"

var githubTarget = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$")

type GitHub struct{ Fetcher wg.FetchProvider }

func GitHubSpec(target string) Spec {
	return Spec{Owner: "preview", Dataset: "oss.github.v1/" + strings.ToLower(target), Targets: []string{strings.ToLower(target)}, Required: []string{"full_name", "repository_id", "html_url", "archived"}, Hosts: []string{githubHost}}
}
func (g GitHub) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if g.Fetcher == nil || len(s.Targets) != 1 || !githubTarget.MatchString(s.Targets[0]) {
		return nil, fmt.Errorf("one valid public repository required")
	}
	target := s.Targets[0]
	endpoint := "https://" + githubHost + "/repos/" + target
	a, e := g.Fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: 256 * 1024})
	mt, _, parseErr := mime.ParseMediaType(a.ContentType)
	if e != nil || parseErr != nil || mt != "application/json" || a.StatusCode != 200 || a.FinalURL != endpoint || len(a.Redirects) != 0 || a.FetchedAt.IsZero() {
		return nil, fmt.Errorf("official GitHub response unavailable")
	}
	var v struct {
		ID       int64
		Name     string `json:"full_name"`
		URL      string `json:"html_url"`
		Archived *bool
		Private  *bool
	}
	if e = json.Unmarshal(a.Body, &v); e != nil || v.ID <= 0 || !strings.EqualFold(v.Name, target) || v.URL != "https://github.com/"+v.Name || v.Archived == nil || v.Private == nil || *v.Private {
		return nil, fmt.Errorf("repository identity or public status not verified")
	}
	f := func(value, locator string) Fact {
		return Fact{Value: value, URL: endpoint, Locator: locator, Method: "official_api"}
	}
	return []Record{{ID: target, At: a.FetchedAt.UTC(), Fields: map[string]Fact{"full_name": f(v.Name, "/full_name"), "repository_id": f(strconv.FormatInt(v.ID, 10), "/id"), "html_url": f(v.URL, "/html_url"), "archived": f(strconv.FormatBool(*v.Archived), "/archived")}}}, nil
}
