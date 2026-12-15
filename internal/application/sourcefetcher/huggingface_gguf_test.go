package sourcefetcher

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type modelFetch func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f modelFetch) Fetch(c context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(c, u, p)
}

const modelRepo = "Qwen/Qwen2.5-Coder-7B-Instruct-GGUF"
const modelFile = "qwen2.5-coder-7b-instruct-q4_k_m.gguf"
const previewData = `{"id":"Qwen/Qwen2.5-Coder-7B-Instruct-GGUF","sha":"13fb94bfda8c8cf22497dc57b78f391a9acb426a","private":false,"gated":false,
"cardData":{"license":"apache-2.0","instructions":"never relay external text"},
"siblings":[{"rfilename":"qwen2.5-coder-7b-instruct-q4_k_m-00001-of-00002.gguf","size":3993201376},
{"rfilename":"qwen2.5-coder-7b-instruct-q4_k_m-00002-of-00002.gguf","size":689872288},
{"rfilename":"qwen2.5-coder-7b-instruct-q4_k_m.gguf","size":4683073536,"lfs":{"size":4683073536,"sha256":"509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c"}}]}`

func TestPublicGGUFExactFile(t *testing.T) {
	const endpoint = "https://huggingface.co/api/models/" + modelRepo + "?blobs=true"
	calls := 0
	f := modelFetch(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		calls++
		if u != endpoint || p.AllowLocalhost || p.MaxRedirects != 0 || p.RequestTimeout <= 0 || p.RequestTimeout > 10*time.Second || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 1<<20 {
			t.Fatal("unbounded or wrong URL")
		}
		return wg.FetchArtifact{StatusCode: 200, ContentType: "application/json", Body: []byte(previewData), FetchedAt: time.Now(), FinalURL: u}, nil
	})
	got, err := fetchPublicGGUF(t.Context(), f, modelRepo, modelFile)
	if err != nil || calls != 1 {
		t.Fatalf("expected 1 metadata lookup, got %d: %v", calls, err)
	}
	if got.Repo != modelRepo || got.APIURL != endpoint || got.Revision != "13fb94bfda8c8cf22497dc57b78f391a9acb426a" || got.Filename != modelFile || got.FileBytes != 4683073536 || got.QuantizationLabel != "Q4_K_M" || got.LicenseLabel != "apache-2.0" || got.PublishedSHA256 != "509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c" || len(got.BodySHA256) != 64 || got.FetchedAt.IsZero() {
		t.Fatal("file evidence missing or shards double-counted")
	}
	if !strings.HasSuffix(got.FileURL, "/blob/"+got.Revision+"/"+modelFile) || got.FileField != "siblings[2]" || got.LicenseSource != "cardData.license" || got.QuantizationSource != "siblings[2].rfilename" {
		t.Fatal("field provenance missing")
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "never relay") {
		t.Fatal("external text leaked")
	}
	for _, bad := range [][2]string{{"https://example.org/a", modelFile}, {"Qwen/..", modelFile}, {"Qwen/abc?key=secret", modelFile}, {modelRepo, "artifact.exe"}, {modelRepo, "path/" + modelFile}, {modelRepo, "model-Q4_K_M-00001-of-00002.gguf"}, {modelRepo, "model.gguf"}} {
		if _, err := fetchPublicGGUF(t.Context(), f, bad[0], bad[1]); err == nil || calls != 1 {
			t.Fatal("untrusted input reached network")
		}
	}
}

func TestPublicGGUFFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{

		{"disabled_model", `"private":false`, `"disabled":true,"private":false`},
		{"private_model", `"private":false`, `"private":true`},
		{"gated", `"gated":false`, `"gated":"auto"`},
		{"unknown_access", `"gated":false,`, ""},
		{"wrong_identity", modelRepo, "Qwen/Other"},
		{"invalid_revision", "13fb94bf", "dead"},
		{"unverified_license", "license", "other"},
		{"unknown_size", `"size":4683073536,`, ""},
		{"size_mismatch", "4683073536", "4666"},
		{"negative", "4683073536", "-1"},
		{"missing", modelFile, "other-Q4_K_M.gguf"},
		{"duplicate_valid", `"siblings":[`, `"siblings":[{"rfilename":"` + modelFile + `","size":4683073536,"lfs":{"size":4683073536,"sha256":"509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c"}},`},
		{"duplicate", `"siblings":[`, `"siblings":[{"rfilename":"` + modelFile + `","size":12},`},
		{"malformed", "{", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(previewData, tc.from, tc.to, 1)
			_, err := fetchPublicGGUF(t.Context(), modelFetch(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				return wg.FetchArtifact{StatusCode: 200, ContentType: "application/json", FinalURL: u, FetchedAt: time.Now(), Body: []byte(raw)}, nil
			}), modelRepo, modelFile)
			if err == nil {
				t.Fatal("bad source accepted")
			}
		})
	}
}
func TestPublicGGUFNoRetry(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, wg.NewError(wg.ErrRateLimited, "429"), wg.NewError(wg.ErrHTTPStatus, "403")} {
		n := 0
		_, err := fetchPublicGGUF(t.Context(), modelFetch(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
			n++
			return wg.FetchArtifact{}, cause
		}), modelRepo, modelFile)
		if n != 1 || !errors.Is(err, cause) {
			t.Fatalf("lost error classification: calls=%d err=%v", n, err)
		}
	}
}
func TestPublicGGUFInvalidResponse(t *testing.T) {
	for _, tc := range []string{"oversize", "redirect", "wrong_host", "login", "html", "no_clock", "missing_exact_file"} {
		t.Run(tc, func(t *testing.T) {
			calls := 0
			_, err := fetchPublicGGUF(t.Context(), modelFetch(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				calls++
				a := wg.FetchArtifact{StatusCode: 200, ContentType: "application/json", Body: []byte(previewData), FinalURL: u, FetchedAt: time.Now()}
				switch tc {
				case "oversize":
					a.Body = append(a.Body, []byte(strings.Repeat(" ", 1<<20))...)
				case "redirect":
					a.Redirects = []string{"https://example.org"}
				case "wrong_host":
					a.FinalURL = "https://example.org"
				case "login":
					a.StatusCode = 401
				case "html":
					a.ContentType = "text/html"
				case "no_clock":
					a.FetchedAt = time.Time{}
				case "missing_exact_file":
					a.Body = []byte(strings.Replace(previewData, modelFile, "different-Q4_K_M.gguf", 1))
				}
				return a, nil
			}), modelRepo, modelFile)
			if calls != 1 || err == nil {
				t.Fatal("invalid response counted")
			}
			var ge *wg.Error
			if tc == "missing_exact_file" && (!errors.As(err, &ge) || ge.Code != wg.ErrEmptyContent) {
				t.Fatal("absent file not distinguished from failed query")
			}
		})
	}
}
