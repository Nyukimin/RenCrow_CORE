package datacollection

import (
	"context"
	"fmt"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"testing"
	"time"
)

type fakeHTTP func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f fakeHTTP) Fetch(c context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(c, u, p)
}
func TestGitHubSourceMustMatchTargetAndOrigin(t *testing.T) {
	for _, test := range []struct {
		name, full, final string
		status            int
		good              bool
	}{
		{"ok", "golang/go", "https://api.github.com/repos/golang/go", 200, true},
		{"wrong", "other/repo", "https://api.github.com/repos/golang/go", 200, false},
		{"redirect", "golang/go", "https://elsewhere.test/repo", 200, false},
		{"rate", "golang/go", "https://api.github.com/repos/golang/go", 429, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				if u != "https://api.github.com/repos/golang/go" {
					t.Fatal(u)
				}
				return wg.FetchArtifact{FinalURL: test.final, StatusCode: test.status, ContentType: "application/json", FetchedAt: time.Now(), Body: []byte(fmt.Sprintf("{\"id\":23096959,\"full_name\":%q,\"html_url\":\"https://github.com/golang/go\",\"archived\":false,\"private\":false}", test.full))}, nil
			})
			s := GitHubSpec("golang/go")
			r, e := (GitHub{Fetcher: f}).Fetch(context.Background(), s)
			if test.good {
				if e != nil || len(r) != 1 || r[0].Fields["repository_id"].Value != "23096959" {
					t.Fatalf("%+v %v", r, e)
				}
			} else if e == nil {
				t.Fatal("incorrect source treated as success")
			}
		})
	}
}
