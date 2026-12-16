package main

import (
	"context"
	"database/sql"
	"fmt"
)

// clearMatchupTables: the answers each matchup kind keeps, and the model
// update cause its writes use.
var clearMatchupTables = map[string]struct{ table, cause string }{
	"performer": {"performer_matchup", "performer_matchup"},
	"studio":    {"studio_matchup", "studio_matchup"},
}

// opClearMatchups deletes every matchup answer of one kind (performer or
// studio), so the ladder starts over, and leaves the rest of Curator's data
// alone. Ratings Curator wrote to Stash stay recorded for Restore.
func opClearMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "clear_matchups",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			kind := pythonStrOrEmpty(args.get("kind"))
			spec, ok := clearMatchupTables[kind]
			if !ok {
				return jvNull(), fmt.Errorf("kind must be performer or studio")
			}
			if pythonStrOrEmpty(args.get("confirmation")) != "CLEAR" {
				return jvNull(), fmt.Errorf("clearing matchups requires confirmation")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			ensureAutoWorker(pluginDir, payload, settings, db)
			var removed int64
			err = withTxn(db, func(conn *sql.Conn) error {
				result, err := conn.ExecContext(context.Background(), `DELETE FROM `+spec.table)
				if err != nil {
					return err
				}
				if removed, err = result.RowsAffected(); err != nil {
					return err
				}
				// Its tournaments go too: a fresh ladder starts without titles.
				if _, err := conn.ExecContext(context.Background(), `DELETE FROM matchup_tournament WHERE kind = ?`, kind); err != nil {
					return err
				}
				if removed == 0 {
					return nil
				}
				return coordinatorRequest(conn, spec.cause, nowMs())
			})
			if err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("kind", jvStr(kind)),
				jvKey("removed", jvInt(removed)),
			), nil
		})
}
