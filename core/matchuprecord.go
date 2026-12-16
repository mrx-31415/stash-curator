package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// matchupKindSpec: where one matchup kind keeps its answers and names.
type matchupKindSpec struct {
	answers, left, right string // answer table and its id columns
	names, nameID        string // name table and its id column
}

var matchupKindSpecs = map[string]matchupKindSpec{
	"performer": {"performer_matchup", "left_performer_id", "right_performer_id", "source_performer", "performer_id"},
	"studio":    {"studio_matchup", "left_studio_id", "right_studio_id", "source_studio", "studio_id"},
}

func matchupKindArg(args jVal) (string, matchupKindSpec, error) {
	kind := pythonStrOrEmpty(args.get("kind"))
	spec, ok := matchupKindSpecs[kind]
	if !ok {
		return "", spec, fmt.Errorf("kind must be performer or studio")
	}
	return kind, spec, nil
}

// tournamentTitles: tournaments each id has won, for one kind.
func tournamentTitles(db dbx, kind string) (map[string]int64, error) {
	rows, err := db.Query(`SELECT champion_id, count(*) FROM matchup_tournament WHERE kind = ? GROUP BY champion_id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// withTournamentTitles adds "titles" (tournaments won) to each rung that has
// any; idKey names the rung's id field.
func withTournamentTitles(db dbx, kind, idKey string, ladder jVal) (jVal, error) {
	titles, err := tournamentTitles(db, kind)
	if err != nil || len(titles) == 0 || ladder.kind != jArr {
		return ladder, err
	}
	for i, rung := range ladder.arr {
		if n := titles[rung.get(idKey).asString()]; n > 0 {
			rung.set("titles", jvInt(n))
			ladder.arr[i] = rung
		}
	}
	return ladder, nil
}

// opRecordTournament saves a finished tournament: its champion, the
// runner-up (none for a walkover final) and how many took part.
func opRecordTournament(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "record_tournament",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			kind, _, err := matchupKindArg(args)
			if err != nil {
				return jvNull(), err
			}
			champion := strings.TrimSpace(pythonStrOrEmpty(args.get("champion_id")))
			runnerUp := strings.TrimSpace(pythonStrOrEmpty(args.get("runner_up_id")))
			size := argsInt(args, "size", 0)
			if champion == "" || size < 2 || champion == runnerUp {
				return jvNull(), fmt.Errorf("a tournament needs a champion, a different runner-up and at least two entrants")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			var second sql.NullString
			if runnerUp != "" {
				second = sql.NullString{String: runnerUp, Valid: true}
			}
			var id int64
			err = withTxn(db, func(conn *sql.Conn) error {
				result, err := conn.ExecContext(context.Background(), `INSERT INTO matchup_tournament
(kind, champion_id, runner_up_id, size, finished_at_ms) VALUES (?, ?, ?, ?, ?)`, kind, champion, second, size, nowMs())
				if err != nil {
					return err
				}
				id, err = result.LastInsertId()
				return err
			})
			if err != nil {
				return jvNull(), err
			}
			titles, err := tournamentTitles(db, kind)
			if err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("tournament_id", jvInt(id)),
				jvKey("titles", jvInt(titles[champion])),
			), nil
		})
}

// opGetMatchupRecord: one performer's (or studio's) record: wins, losses
// and ties overall and against each opponent (most met first), and the
// tournaments they won or reached the final of.
func opGetMatchupRecord(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_matchup_record",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			kind, spec, err := matchupKindArg(args)
			if err != nil {
				return jvNull(), err
			}
			id := strings.TrimSpace(pythonStrOrEmpty(args.get("id")))
			if id == "" {
				return jvNull(), fmt.Errorf("id is required")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			// Each answer about them, from their side: the opponent and the
			// result (1 won, 0 lost, 0.5 about the same).
			rows, err := db.Query(fmt.Sprintf(`SELECT CASE WHEN m.%[2]s = ? THEN m.%[3]s ELSE m.%[2]s END AS opponent,
       CASE WHEN m.outcome = 'tie' THEN 0.5
            WHEN (m.outcome = 'left') = (m.%[2]s = ?) THEN 1.0 ELSE 0.0 END AS score,
       m.occurred_at_ms
FROM %[1]s m WHERE m.%[2]s = ? OR m.%[3]s = ? ORDER BY m.matchup_id`, spec.answers, spec.left, spec.right), id, id, id, id)
			if err != nil {
				return jvNull(), err
			}
			type versus struct {
				id                 string
				wins, losses, ties int64
				lastMs             int64
			}
			byOpponent := map[string]*versus{}
			var total matchupRecord
			for rows.Next() {
				var opponent string
				var score float64
				var at int64
				if err := rows.Scan(&opponent, &score, &at); err != nil {
					rows.Close()
					return jvNull(), err
				}
				v := byOpponent[opponent]
				if v == nil {
					v = &versus{id: opponent}
					byOpponent[opponent] = v
				}
				switch {
				case score > 0.5:
					v.wins++
					total.wins++
				case score < 0.5:
					v.losses++
					total.losses++
				default:
					v.ties++
					total.ties++
				}
				v.lastMs = at
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return jvNull(), err
			}
			names := map[string]string{}
			nameRows, err := db.Query(fmt.Sprintf(`SELECT %[2]s, coalesce(name, '') FROM %[1]s`, spec.names, spec.nameID))
			if err != nil {
				return jvNull(), err
			}
			for nameRows.Next() {
				var key, name string
				if err := nameRows.Scan(&key, &name); err != nil {
					nameRows.Close()
					return jvNull(), err
				}
				names[key] = name
			}
			nameRows.Close()
			list := make([]*versus, 0, len(byOpponent))
			for _, v := range byOpponent {
				list = append(list, v)
			}
			sort.Slice(list, func(i, j int) bool {
				a, b := list[i], list[j]
				if na, nb := a.wins+a.losses+a.ties, b.wins+b.losses+b.ties; na != nb {
					return na > nb
				}
				if a.lastMs != b.lastMs {
					return a.lastMs > b.lastMs
				}
				return a.id < b.id
			})
			opponents := jvArr()
			for _, v := range list {
				opponents.arr = append(opponents.arr, jvObj(
					jvKey("id", jvStr(v.id)), jvKey("name", jvStr(names[v.id])),
					jvKey("wins", jvInt(v.wins)), jvKey("losses", jvInt(v.losses)), jvKey("ties", jvInt(v.ties)),
					jvKey("last_ms", jvInt(v.lastMs)),
				))
			}
			tRows, err := db.Query(`SELECT champion_id, coalesce(runner_up_id, ''), size, finished_at_ms
FROM matchup_tournament WHERE kind = ? AND (champion_id = ? OR runner_up_id = ?) ORDER BY finished_at_ms DESC`, kind, id, id)
			if err != nil {
				return jvNull(), err
			}
			tournaments := jvArr()
			for tRows.Next() {
				var champion, second string
				var size, at int64
				if err := tRows.Scan(&champion, &second, &size, &at); err != nil {
					tRows.Close()
					return jvNull(), err
				}
				won := champion == id
				other := second
				if !won {
					other = champion
				}
				tournaments.arr = append(tournaments.arr, jvObj(
					jvKey("won", jvBool(won)), jvKey("size", jvInt(size)), jvKey("finished_at_ms", jvInt(at)),
					jvKey("opponent_id", jvStr(other)), jvKey("opponent_name", jvStr(names[other])),
				))
			}
			tRows.Close()
			if err := tRows.Err(); err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("id", jvStr(id)),
				jvKey("name", jvStr(names[id])),
				jvKey("wins", jvInt(total.wins)), jvKey("losses", jvInt(total.losses)), jvKey("ties", jvInt(total.ties)),
				jvKey("opponents", opponents),
				jvKey("tournaments", tournaments),
			), nil
		})
}
