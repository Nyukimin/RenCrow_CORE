package viewer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const musicBrainzRoot = "https://musicbrainz.org/"

var recordingUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var allowedLyricsReference = regexp.MustCompile(`^https://www\.uta-net\.com/song/[0-9]{1,12}/$`)
var invalidRecording = errors.New("invalid recording evidence")

type musicBrainzRecording struct {
	ID        string
	Title     string
	Credits   []struct{ Artist struct{ ID, Name string } } `json:"artist-credit"`
	Relations []struct {
		Type   string
		Target string `json:"target-type"`
		Work   struct {
			ID, Language string
			Languages    []string
			Relations    []struct {
				Type   string
				Target string `json:"target-type"`
				URL    struct{ Resource string }
			}
		}
	}
}

// ImportMusicBrainzRecording projects a known public recording into an initialized
// hobby graph. The caller supplies a DB, not a path resolved against production.
// Only single-artist credits qualify; ambiguous credits are not guessed. An
// explicit work link is evidence of a reference, never evidence of lyric rights.
func ImportMusicBrainzRecording(ctx context.Context, db *sql.DB, id string, raw []byte, fetchedAt time.Time) error {
	var rec musicBrainzRecording
	if db == nil || !recordingUUID.MatchString(id) || fetchedAt.IsZero() || len(raw) > 512<<10 || !utf8.Valid(raw) || json.Unmarshal(raw, &rec) != nil || rec.ID != id || len(rec.Credits) != 1 {
		return invalidRecording
	}
	artist := rec.Credits[0].Artist
	if !recordingUUID.MatchString(artist.ID) {
		return invalidRecording
	}
	for _, s := range []string{artist.Name, rec.Title} {
		if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\r\n\x00") || utf8.RuneCountInString(s) > 256 {
			return invalidRecording
		}
	}
	meta := map[string]string{"recording_mbid": id, "artist_mbid": artist.ID, "source_field": "artist-credit[0].artist", "title_field": "title"}
	var workID, ref string
	for _, r := range rec.Relations {
		if r.Type != "performance" || r.Target != "work" {
			continue
		}
		if workID != "" || !recordingUUID.MatchString(r.Work.ID) {
			return invalidRecording
		}
		workID = r.Work.ID
		meta["work_mbid"] = workID
		meta["work_url"] = musicBrainzRoot + "work/" + workID
		japanese := r.Work.Language == "jpn"
		if len(r.Work.Languages) > 0 {
			japanese = (r.Work.Language == "" || japanese) && len(r.Work.Languages) == 1 && r.Work.Languages[0] == "jpn"
		}
		for _, link := range r.Work.Relations {
			if japanese && link.Target == "url" && link.Type == "lyrics" && allowedLyricsReference.MatchString(link.URL.Resource) {
				if ref != "" && ref != link.URL.Resource {
					return invalidRecording
				}
				ref = link.URL.Resource
				meta["work_lyrics_reference"] = ref
			}
		}
	}
	data, _ := json.Marshal(meta)
	const src = "musicbrainz"
	songID := "music:song:" + musicID(src, id)
	artistID := "music:artist:" + musicID(src, artist.ID)
	songURL := musicBrainzRoot + "recording/" + id
	stamp := fetchedAt.UTC().Format(time.RFC3339Nano)
	digest := sha256.Sum256(raw)
	sum := hex.EncodeToString(digest[:])
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range []struct{ key, kind, title, url, metadata string }{
		{artistID, "artist", artist.Name, musicBrainzRoot + "artist/" + artist.ID, "{}"},
		{songID, "song", rec.Title, songURL, string(data)},
	} {
		_, err = tx.ExecContext(ctx, `INSERT INTO hobby_items(item_id,category,item_type,title,normalized_title,canonical_source,canonical_url,metadata_json) VALUES (?,'music',?,?,?,?,?,?) ON CONFLICT(item_id) DO NOTHING`, item.key, item.kind, item.title, strings.ToLower(item.title), src, item.url, item.metadata)
		if err != nil {
			return err
		}
		// Fail closed on identity/evidence drift; do not silently replace curated rows.
		var ok int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM hobby_items WHERE item_id=? AND category='music' AND item_type=? AND title=? AND canonical_source=? AND canonical_url=? AND (?='artist' OR metadata_json=?)`, item.key, item.kind, item.title, src, item.url, item.kind, item.metadata).Scan(&ok)
		if err != nil {
			return err
		}
		if ok != 1 {
			return fmt.Errorf("%w: %s", errMusicSourceConflict, item.kind)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hobby_relations(relation_id,from_item_id,to_item_id,relation_type,source,evidence_url,evidence_json) VALUES(?,?,?,'performed',?,?,?) ON CONFLICT(relation_id) DO NOTHING`, "music:relation:"+musicID(artistID, songID, "performed"), artistID, songID, src, songURL, string(data))
	if err != nil {
		return err
	}
	if ref != "" {
		// This points to the linked work, not to a fetched lyric or a recording transcript.
		_, err = tx.ExecContext(ctx, `INSERT INTO hobby_music_lyrics(lyrics_id,song_item_id,source,source_record_id,canonical_url,language,rights_status,storage_mode,content_sha256,fetched_at) VALUES(?,?,'musicbrainz_work',?,?,'ja','unknown','reference_only','',?) ON CONFLICT(lyrics_id) DO NOTHING`, "music:lyrics:"+musicID(songID, workID), songID, id+":"+workID, ref, stamp)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hobby_music_collection_receipts(receipt_id,run_id,provider,entity_kind,source_record_id,canonical_url,status,artifact_sha256,fetched_at,metadata_json) VALUES(?,?,'musicbrainz','song',?,?,'imported',?,?,?) ON CONFLICT(receipt_id) DO NOTHING`, "music:receipt:"+musicID(id, sum), "music:lookup:"+musicID(id, sum), id, songURL, sum, stamp, string(data))
	if err != nil {
		return err
	}
	return tx.Commit()
}
