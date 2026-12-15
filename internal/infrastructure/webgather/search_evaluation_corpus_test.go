package webgather

import (
	"bufio"
	"net/url"
	"os"
	"strings"
	"testing"
)

// Static acceptance corpus: no search sends and no network reads.
func TestDirectorySearchEvaluationCorpus(t *testing.T) {
	f, err := os.Open("testdata/search_ab_20261215.tsv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	counts := map[string]int{"tech": 0, "github": 0, "paper": 0, "ja": 0}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		row := strings.Split(scanner.Text(), "\t")
		if len(row) != 4 || strings.TrimSpace(row[1]) == "" || strings.TrimSpace(row[3]) == "" {
			t.Fatal("case is missing query/source/evidence")
		}
		if _, ok := counts[row[0]]; !ok {
			t.Fatalf("unexpected case category: %s", row[0])
		}
		u, err := url.Parse(row[2])
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			t.Fatalf("case contains a non-canonical source: %s", row[2])
		}
		key := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") + strings.TrimRight(u.EscapedPath(), "/")
		if seen[key] {
			t.Fatalf("duplicate source: %s", key)
		}
		seen[key] = true
		counts[row[0]]++
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	for key, n := range counts {
		if n != 6 {
			t.Errorf("%s: expected 6 suitable source cases, got %d", key, n)
		}
	}
}
