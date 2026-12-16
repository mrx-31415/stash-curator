package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Writing the matchup ladder to Stash performer ratings (Curate -> Your
// ladder). The page reads the live ratings from Stash, records here what it
// is about to write and what was there before, then writes them to Stash.
// While Stash still holds a rating Curator wrote, the model reads the one
// from before (ownPerformerRatingSQL), and Restore can put it back.

// opGetPerformerLadder: the whole ladder for the ladder page, with how many
// ratings Curator has written that it could restore.
func opGetPerformerLadder(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_performer_ladder",
		func(settings jVal) (jVal, error) {
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			ladder, err := currentMatchupLadder(db, nil, matchupRankedAnswers(settings))
			if err != nil {
				return jvNull(), err
			}
			if ladder, err = withTournamentTitles(db, "performer", "performer_id", ladder); err != nil {
				return jvNull(), err
			}
			writes, err := ratingWrites(db)
			if err != nil {
				return jvNull(), err
			}
			takes, takeIDs, err := performerTakeAvailability(db)
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("ladder", ladder),
				jvKey("rating_writes", writes), jvKey("performer_takes", jvBool(takes)), jvKey("takes", takeIDs)), nil
		})
}

// opListRatingWrites: every rating Curator wrote, with the one before it.
func opListRatingWrites(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "list_rating_writes",
		func(settings jVal) (jVal, error) {
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			writes, err := ratingWrites(db)
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("items", writes)), nil
		})
}

func ratingWrites(db dbx) (jVal, error) {
	rows, err := db.Query(`SELECT performer_id, original_rating100, written_rating100, written_at_ms
FROM performer_rating_write ORDER BY performer_id`)
	if err != nil {
		return jvNull(), err
	}
	defer rows.Close()
	out := jvArr()
	for rows.Next() {
		var id string
		var original sql.NullInt64
		var written, at int64
		if err := rows.Scan(&id, &original, &written, &at); err != nil {
			return jvNull(), err
		}
		item := jvObj(jvKey("performer_id", jvStr(id)), jvKey("written_rating100", jvInt(written)), jvKey("written_at_ms", jvInt(at)))
		if original.Valid {
			item.set("original_rating100", jvInt(original.Int64))
		} else {
			item.set("original_rating100", jvNull())
		}
		out.arr = append(out.arr, item)
	}
	return out, rows.Err()
}

// opRecordRatingWrites records ratings the page is about to write: items of
// performer_id, current_rating100 (what Stash holds now; null when unrated)
// and written_rating100. A performer Curator already wrote keeps the
// original from then, as long as Stash still holds Curator's value; if it
// was changed since, the current rating is the new original.
func opRecordRatingWrites(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "record_rating_writes",
		func(settings jVal) (jVal, error) {
			items := payload.get("args").get("items")
			if !isList(items) {
				return jvNull(), fmt.Errorf("items must be a list")
			}
			type write struct {
				id      string
				current sql.NullInt64
				written int64
			}
			var writes []write
			for _, item := range items.arr {
				id := strings.TrimSpace(pythonStrOrEmpty(item.get("performer_id")))
				written := int64(number(item.get("written_rating100")))
				if id == "" || written < 1 || written > 100 {
					return jvNull(), fmt.Errorf("each item needs a performer_id and a written_rating100 from 1 to 100")
				}
				w := write{id: id, written: written}
				if current := item.get("current_rating100"); current.kind != jNull {
					w.current = sql.NullInt64{Int64: int64(number(current)), Valid: true}
				}
				writes = append(writes, w)
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			at := nowMs()
			err = withTxn(db, func(conn *sql.Conn) error {
				for _, w := range writes {
					if _, err := conn.ExecContext(context.Background(), `
INSERT INTO performer_rating_write(performer_id, original_rating100, written_rating100, written_at_ms)
VALUES (?, ?, ?, ?)
ON CONFLICT(performer_id) DO UPDATE SET
  original_rating100 = CASE WHEN performer_rating_write.written_rating100 IS excluded.original_rating100
    THEN performer_rating_write.original_rating100 ELSE excluded.original_rating100 END,
  written_rating100 = excluded.written_rating100,
  written_at_ms = excluded.written_at_ms`, w.id, w.current, w.written, at); err != nil {
						return err
					}
					// Curator's copy of Stash follows at once (a sync would
					// bring the same), so the ladder shows it straight away.
					if _, err := conn.ExecContext(context.Background(),
						`UPDATE source_performer SET rating100 = ? WHERE performer_id = ?`, w.written, w.id); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("recorded", jvInt(int64(len(writes))))), nil
		})
}

// opClearRatingWrites forgets written ratings (restored, or changed in Stash
// since): items of performer_id and rating100, the rating Stash holds now
// (null: unrated). Curator's copy of Stash takes it at once: a sync never
// clears a rating, and a stale copy of Curator's value would otherwise be
// read as yours once its record is gone.
func opClearRatingWrites(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "clear_rating_writes",
		func(settings jVal) (jVal, error) {
			items := payload.get("args").get("items")
			if !isList(items) {
				return jvNull(), fmt.Errorf("items must be a list")
			}
			type cleared struct {
				id     string
				rating sql.NullInt64
			}
			var list []string
			var clears []cleared
			for _, item := range items.arr {
				c := cleared{id: strings.TrimSpace(pythonStrOrEmpty(item.get("performer_id")))}
				if c.id == "" {
					return jvNull(), fmt.Errorf("each item needs a performer_id")
				}
				if rating := item.get("rating100"); rating.kind != jNull {
					c.rating = sql.NullInt64{Int64: int64(number(rating)), Valid: true}
				}
				list = append(list, c.id)
				clears = append(clears, c)
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			var count int64
			err = withTxn(db, func(conn *sql.Conn) error {
				for _, c := range clears {
					if _, err := conn.ExecContext(context.Background(),
						`UPDATE source_performer SET rating100 = ? WHERE performer_id = ?`, c.rating, c.id); err != nil {
						return err
					}
				}
				result, err := conn.ExecContext(context.Background(),
					`DELETE FROM performer_rating_write WHERE performer_id IN (SELECT value FROM json_each(?))`, jsonIDs(list))
				if err != nil {
					return err
				}
				count, err = result.RowsAffected()
				return err
			})
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("cleared", jvInt(count))), nil
		})
}
