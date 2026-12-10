package viewer

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCurrentBehavior_PersonDetailPreferenceCount records the current person-detail
// preference count. It fixes the observed JSON. It does not define a new contract.
func TestCurrentBehavior_PersonDetailPreferenceCount(t *testing.T) {
	t.Run("table missing", func(t *testing.T) {
		assertPersonPreferenceDetail(t, seedMovieCatalogTestDB(t), false, 0)
	})
	t.Run("table empty", func(t *testing.T) {
		dbPath := seedMovieCatalogTestDB(t)
		execMovieCatalogSQL(t, dbPath, `CREATE TABLE movie_preference_signals(
  signal_id TEXT PRIMARY KEY,
  signal_type TEXT NOT NULL,
  target_id TEXT,
  target_label TEXT NOT NULL,
  weight REAL NOT NULL DEFAULT 1.0,
  evidence_json TEXT NOT NULL,
  generated_by TEXT NOT NULL,
  generated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
)`)
		assertPersonPreferenceDetail(t, dbPath, false, 0)
	})
	t.Run("positive weight", func(t *testing.T) {
		dbPath := seedMovieCatalogTestDB(t)
		execMovieCatalogSQL(t, dbPath, `CREATE TABLE movie_preference_signals(
  signal_id TEXT PRIMARY KEY,
  signal_type TEXT NOT NULL,
  target_id TEXT,
  target_label TEXT NOT NULL,
  weight REAL NOT NULL DEFAULT 1.0,
  evidence_json TEXT NOT NULL,
  generated_by TEXT NOT NULL,
  generated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO movie_preference_signals(signal_id,signal_type,target_id,target_label,weight,evidence_json,generated_by)
VALUES('pref_current','actor_affinity','30003','ケビン・スペイシー',1.0,'{}','user');`)
		assertPersonPreferenceDetail(t, dbPath, true, 1)
	})
	t.Run("non-positive weight", func(t *testing.T) {
		dbPath := seedMovieCatalogTestDB(t)
		execMovieCatalogSQL(t, dbPath, `CREATE TABLE movie_preference_signals(
  signal_id TEXT PRIMARY KEY,
  signal_type TEXT NOT NULL,
  target_id TEXT,
  target_label TEXT NOT NULL,
  weight REAL NOT NULL DEFAULT 1.0,
  evidence_json TEXT NOT NULL,
  generated_by TEXT NOT NULL,
  generated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO movie_preference_signals(signal_id,signal_type,target_id,target_label,weight,evidence_json,generated_by)
VALUES('pref_zero','person_affinity','30003','ケビン・スペイシー',0,'{}','user');`)
		assertPersonPreferenceDetail(t, dbPath, false, 0)
	})
}

func execMovieCatalogSQL(t *testing.T, dbPath, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath+"?_time_format=sqlite")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatalf("sql: %v", err)
	}
}

func assertPersonPreferenceDetail(t *testing.T, dbPath string, wantFavorite bool, wantCount int) {
	t.Helper()
	h := HandleMovieCatalog(MovieCatalogOptions{DBPath: dbPath})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/viewer/movie-catalog?action=person&id=30003", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Detail struct {
			Person movieCatalogPersonItem `json:"person"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if out.Detail.Person.Favorite != wantFavorite || out.Detail.Person.PreferenceCount != wantCount {
		t.Fatalf("current person detail favorite=%v count=%d, observed want favorite=%v count=%d",
			out.Detail.Person.Favorite, out.Detail.Person.PreferenceCount, wantFavorite, wantCount)
	}
}
