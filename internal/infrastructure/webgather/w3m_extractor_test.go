package webgather

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func sampleW3M(body string) wg.FetchArtifact {
	return wg.FetchArtifact{ProviderName: "http", StatusCode: 200, ContentType: "text/html", FinalURL: "https://example.org/book", Body: []byte(body)}
}
func TestW3MSanitizedLocalInput(t *testing.T) {
	a := sampleW3M("<html><title>書誌</title><main><meta http-equiv=refresh content=\"0;url=https://invalid.example/\"><script>discard-script</script><iframe src='https://invalid.example/frame'></iframe><a href='file:///secret' onclick='discard-event'>出典</a><img src='https://invalid.example/image'><p hidden>discard-hidden</p><table><tr><td>第2版</td><td>&lt;meta&gt;</td></tr></table></main></html>")
	calls := 0
	doc, err := extractW3M(t.Context(), a, func(_ context.Context, data []byte) (string, error) {
		calls++
		s := string(data)
		for _, bad := range []string{"href=", "file:", "src=", "https:", "discard", "<meta"} {
			if strings.Contains(s, bad) {
				t.Fatalf("active input %q", s)
			}
		}
		for _, want := range []string{"第2版", "出典", "<table>", "&lt;meta&gt;"} {
			if !strings.Contains(s, want) {
				t.Fatalf("missing %q in %q", want, s)
			}
		}
		return "第2版  697p\n\x1b", nil
	})
	if err != nil || calls != 1 || doc.Text != "第2版  697p" || doc.Title != "書誌" || doc.Extractor != wg.W3MExtractor || doc.CanonicalURL != a.FinalURL {
		t.Fatalf("doc=%+v err=%v calls=%d", doc, err, calls)
	}
}
func TestW3MRejectsUnsupportedAndDeniedArtifacts(t *testing.T) {
	for _, c := range []struct {
		name                  string
		status                int
		ctype, provider, body string
		want                  wg.ErrorCode
	}{
		{"429", 429, "text/html", "http", "<body>wait</body>", wg.ErrBlockedByPolicy},
		{"401", 401, "text/html", "http", "<body>login</body>", wg.ErrBlockedByPolicy},
		{"partial", 206, "text/html", "http", "<body>partial</body>", wg.ErrBlockedByPolicy},
		{"browser", 200, "text/html", "webwright", "<body>private</body>", wg.ErrBlockedByPolicy},
		{"PDF", 200, "application/pdf", "http", "%PDF-", wg.ErrUnsupportedContentType},
		{"large", 200, "text/html", "http", strings.Repeat("x", w3mMaxHTML+1), wg.ErrBodyTooLarge},
		{"password", 200, "text/html", "http", "<body><form><input type=password></form></body>", wg.ErrBlockedByPolicy},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := sampleW3M(c.body)
			a.StatusCode = c.status
			a.ProviderName = c.provider
			a.ContentType = c.ctype
			_, err := extractW3M(t.Context(), a, func(context.Context, []byte) (string, error) { t.Fatal("must not invoke renderer"); return "", nil })
			var e *wg.Error
			if !errors.As(err, &e) || e.Code != c.want {
				t.Fatalf("got %v want %s", err, c.want)
			}
		})
	}
}
func TestW3MBoundedOutputAndDefaultUnaffected(t *testing.T) {
	var b w3mOutput
	if _, err := b.Write(make([]byte, w3mMaxText)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("x")); err == nil || b.data.Len() != w3mMaxText {
		t.Fatal("unbounded output")
	}
	t.Setenv("RENCROW_WEB_GATHER_W3M", "")
	e := NewBasicExtractor()
	if e.ExtractorEnabled(wg.W3MExtractor) {
		t.Fatal("enabled without configuration")
	}
	a := sampleW3M("<body><main><p>Default extraction remains active.</p></main></body>")
	if _, err := e.Extract(t.Context(), a, wg.DefaultExtractor); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Extract(t.Context(), a, wg.W3MExtractor); err == nil {
		t.Fatal("missing renderer accepted")
	}
}
func TestW3MRealBinary(t *testing.T) {
	if os.Getenv("RENCROW_WEB_GATHER_W3M") == "" {
		t.Skip("requires installed w3m")
	}
	got, err := NewBasicExtractor().Extract(t.Context(), sampleW3M("<title>国立国会図書館</title><main><table><tr><th>版</th><td>第2版</td></tr><tr><th>全国書誌番号</th><td>23854212</td></tr></table></main>"), wg.W3MExtractor)
	if err != nil || !strings.Contains(got.Text, "第2版") || !strings.Contains(got.Text, "23854212") || got.Extractor != "w3m" {
		t.Fatalf("got %+v err=%v", got, err)
	}
}
