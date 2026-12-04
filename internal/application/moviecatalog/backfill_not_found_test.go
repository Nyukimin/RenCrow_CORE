package moviecatalog

import (
	"context"
	"errors"
	"testing"
)

func TestBackfillSourceNotFoundRemainsFailureAndAdvancesNextTarget(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	defer db.Close()
	if _, err := db.Exec(`
INSERT INTO movie_people(movie_id,person_id,role,source,movie_title,person_name,movie_url,person_url)
VALUES('201','100','出演','person_filmography','未取得映画','取得済人物','https://eiga.com/movie/201/','https://eiga.com/person/100/');`); err != nil {
		t.Fatalf("seed second movie target: %v", err)
	}

	firstTarget, ok, err := NextBackfillTarget(context.Background(), db)
	if err != nil || !ok || firstTarget.ID != "200" {
		t.Fatalf("unexpected initial target: %+v ok=%v err=%v", firstTarget, ok, err)
	}
	source404 := &CrawlerServiceError{StatusCode: 404, Code: "SOURCE_NOT_FOUND", Message: "requested source returned 404"}
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(context.Context, CrawlerRequest) (CrawlResult, error) {
		return CrawlResult{}, source404
	})})
	result, runErr := svc.RunOnce(context.Background())
	if runErr == nil || result.Status != "error" {
		t.Fatalf("source 404 must remain an error result: result=%+v err=%v", result, runErr)
	}
	var gotSourceErr *CrawlerServiceError
	if !errors.As(runErr, &gotSourceErr) || gotSourceErr.Code != "SOURCE_NOT_FOUND" {
		t.Fatalf("source 404 cause was not preserved: %v", runErr)
	}
	if result.Target.ID != firstTarget.ID || result.ExternalCrawlJobID != "" || result.ImportedMovies != 0 || result.ImportedPeople != 0 {
		t.Fatalf("404 must not produce a positive import receipt: %+v", result)
	}
	var status, detail string
	if err := db.QueryRow(`SELECT status,error FROM fetch_log WHERE url=?`, firstTarget.URL).Scan(&status, &detail); err != nil {
		t.Fatalf("read durable source 404: %v", err)
	}
	if status != "http_404" || detail == "" {
		t.Fatalf("unexpected source 404 record: status=%q detail=%q", status, detail)
	}

	secondTarget, ok, err := NextBackfillTarget(context.Background(), db)
	if err != nil || !ok || secondTarget.ID != "201" {
		t.Fatalf("source 404 starved the next movie target: target=%+v ok=%v err=%v", secondTarget, ok, err)
	}

	// A newly opened service must observe the persisted exclusion and attempt
	// only the next owner-selected candidate.
	calledWithNextTarget := false
	restarted := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(_ context.Context, request CrawlerRequest) (CrawlResult, error) {
		calledWithNextTarget = request.URL == secondTarget.URL
		return CrawlResult{}, errors.New("temporary crawler failure")
	})})
	_, retryErr := restarted.RunOnce(context.Background())
	if retryErr == nil || !calledWithNextTarget {
		t.Fatalf("reopened service did not move to next target: called_next=%v err=%v", calledWithNextTarget, retryErr)
	}
}

func TestBackfillUnrelated404RemainsRetryable(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	defer db.Close()
	sidecar404 := &CrawlerServiceError{StatusCode: 404, Code: "JOB_NOT_FOUND", Message: "sidecar job not found"}
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(context.Context, CrawlerRequest) (CrawlResult, error) {
		return CrawlResult{}, sidecar404
	})})
	result, runErr := svc.RunOnce(context.Background())
	if runErr == nil || result.Status != "error" {
		t.Fatalf("unrelated 404 must remain a retryable error: result=%+v err=%v", result, runErr)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fetch_log WHERE url=?`, result.Target.URL).Scan(&count); err != nil {
		t.Fatalf("count source exclusions: %v", err)
	}
	if count != 0 {
		t.Fatalf("sidecar job 404 was incorrectly recorded as source absence: count=%d", count)
	}
	target, ok, err := NextBackfillTarget(context.Background(), db)
	if err != nil || !ok || target.ID != result.Target.ID {
		t.Fatalf("unrelated 404 target should remain eligible for retry: target=%+v ok=%v err=%v", target, ok, err)
	}
}

func TestBackfillRecognizesAsyncSourceNotFoundByStableCode(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	defer db.Close()
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(context.Context, CrawlerRequest) (CrawlResult, error) {
		// HTTPCrawler reports an asynchronous failed job as Bad Gateway while
		// preserving the gateway's canonical seed error code.
		return CrawlResult{}, &CrawlerServiceError{StatusCode: 502, Code: "SOURCE_NOT_FOUND", Message: "requested source returned 404"}
	})})
	result, runErr := svc.RunOnce(context.Background())
	if runErr == nil || result.Status != "error" {
		t.Fatalf("asynchronous source 404 must remain an error result: result=%+v err=%v", result, runErr)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM fetch_log WHERE url=?`, result.Target.URL).Scan(&status); err != nil {
		t.Fatalf("read async source 404 record: %v", err)
	}
	if status != "http_404" {
		t.Fatalf("async source 404 was not recorded: status=%q", status)
	}
}

func TestNextBackfillTargetSkipsPersistedPersonSourceNotFound(t *testing.T) {
	_, db := seedBackfillDBPath(t)
	defer db.Close()
	if _, err := db.Exec(`
INSERT INTO movies(movie_id,title,url,synopsis) VALUES('200','取得済映画','https://eiga.com/movie/200/','');
INSERT INTO fetch_log(url,status,error) VALUES('https://eiga.com/person/300/','http_404','SOURCE_NOT_FOUND: requested source returned 404');`); err != nil {
		t.Fatalf("seed fetched movie and person 404: %v", err)
	}
	target, ok, err := NextBackfillTarget(context.Background(), db)
	if err != nil || ok {
		t.Fatalf("persisted person 404 remained eligible: target=%+v ok=%v err=%v", target, ok, err)
	}
}
