package main

import (
	"database/sql"
	"fmt"
	"sort"
)

// The roster behind Fill the ladder: every performer (or studio) with at least
// min_scenes available scenes in your library, with how often and how
// recently you answered about them. The page picks who to place next from it
// (fewest answers first, then longest since the last one) and counts its
// progress over it; the ladder itself is unchanged.

const matchupRosterMinScenes = 1

type matchupRosterEntry struct {
	id, name  string
	library   int64
	answers   int64
	results   string // latest results, oldest first (matchupResults)
	lastMs    int64
	favorite  bool
	value     float64 // learned liking (performers)
	place     int     // estimated ladder place, 0 = top (-1: unknown)
	rating    int64
	hasRating bool
}

// matchupRosterAnswers counts each side's answers and their newest time.
func matchupRosterAnswers(db dbx, table, left, right string) (map[string]int64, map[string]int64, error) {
	rows, err := db.Query(`SELECT id, count(*), max(at) FROM (
  SELECT ` + left + ` AS id, occurred_at_ms AS at FROM ` + table + `
  UNION ALL SELECT ` + right + `, occurred_at_ms FROM ` + table + `) GROUP BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	counts, last := map[string]int64{}, map[string]int64{}
	for rows.Next() {
		var id string
		var n, at int64
		if err := rows.Scan(&id, &n, &at); err != nil {
			return nil, nil, err
		}
		counts[id], last[id] = n, at
	}
	return counts, last, rows.Err()
}

func performerRoster(db dbx, minScenes int64) ([]matchupRosterEntry, error) {
	library, err := performerLibraryCounts(db)
	if err != nil {
		return nil, err
	}
	hidden, err := matchupHiddenScenes(db)
	if err != nil {
		return nil, err
	}
	leftOut, err := matchupLeftOutPerformers(db, hidden)
	if err != nil {
		return nil, err
	}
	counts, last, err := matchupRosterAnswers(db, "performer_matchup", "left_performer_id", "right_performer_id")
	if err != nil {
		return nil, err
	}
	answers, err := readMatchupAnswers(db)
	if err != nil {
		return nil, err
	}
	results := matchupResults(answers)
	marks, err := performerStashMarks(db)
	if err != nil {
		return nil, err
	}
	values := map[string]float64{}
	if modelID, err := currentModelID(db); err == nil && modelID != "" {
		affinities, err := performerAffinities(db, modelID)
		if err != nil {
			return nil, err
		}
		if affinities.kind == jObj {
			for _, pair := range affinities.obj {
				values[pair.key] = pythonFloatOr(pair.val.get("affinity"), 0)
			}
		}
	}
	rows, err := db.Query(`SELECT performer_id, coalesce(name, '') FROM source_performer`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []matchupRosterEntry
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if library[id] < minScenes || leftOut[id] {
			continue
		}
		mark := marks[id]
		out = append(out, matchupRosterEntry{id: id, name: name, library: library[id], answers: counts[id], results: results[id], lastMs: last[id],
			favorite: mark.favorite, value: values[id], place: -1, rating: mark.rating100, hasRating: mark.hasRating})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Everyone's place on the ladder as the server would put them now: the
	// ladder with the whole roster added (learned value, moved to agree with
	// your answers). The page's own ladder holds only answered performers,
	// so this is how a newcomer's card can say where they really stand.
	ids := make([]string, len(out))
	for i, e := range out {
		ids[i] = e.id
	}
	ladder, err := currentMatchupLadder(db, ids, performerMatchupPlacedAnswers)
	if err != nil {
		return nil, err
	}
	place := map[string]int{}
	for i, rung := range ladder.arr {
		place[rung.get("performer_id").asString()] = i
	}
	for i := range out {
		if at, ok := place[out[i].id]; ok {
			out[i].place = at
		}
	}
	return out, nil
}

func studioRoster(db dbx, minScenes int64) ([]matchupRosterEntry, error) {
	library, err := studioLibraryCounts(db)
	if err != nil {
		return nil, err
	}
	counts, last, err := matchupRosterAnswers(db, "studio_matchup", "left_studio_id", "right_studio_id")
	if err != nil {
		return nil, err
	}
	answers, err := readStudioMatchupAnswers(db)
	if err != nil {
		return nil, err
	}
	results := matchupResults(answers)
	rows, err := db.Query(`SELECT studio_id, coalesce(name, ''), favorite, rating100 FROM source_studio`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []matchupRosterEntry
	for rows.Next() {
		var id, name string
		var favorite int64
		var rating sql.NullInt64
		if err := rows.Scan(&id, &name, &favorite, &rating); err != nil {
			return nil, err
		}
		if library[id] < minScenes {
			continue
		}
		out = append(out, matchupRosterEntry{id: id, name: name, library: library[id], answers: counts[id], results: results[id], lastMs: last[id],
			favorite: favorite != 0, place: -1, rating: rating.Int64, hasRating: rating.Valid})
	}
	return out, rows.Err()
}

// sortMatchupRoster: who to place next first. Fewest answers, then the
// longest since the last one, then the most scenes in your library.
func sortMatchupRoster(roster []matchupRosterEntry) {
	sort.Slice(roster, func(i, j int) bool {
		a, b := roster[i], roster[j]
		if a.answers != b.answers {
			return a.answers < b.answers
		}
		if a.lastMs != b.lastMs {
			return a.lastMs < b.lastMs
		}
		if a.library != b.library {
			return a.library > b.library
		}
		return a.id < b.id
	})
}

func opGetMatchupRoster(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_matchup_roster",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			kind := argsString(args, "kind", "performers")
			minScenes := argsInt(args, "min_scenes", matchupRosterMinScenes)
			if minScenes < 1 {
				minScenes = 1
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			var roster []matchupRosterEntry
			switch kind {
			case "performers":
				roster, err = performerRoster(db, minScenes)
			case "studios":
				roster, err = studioRoster(db, minScenes)
			default:
				return jvNull(), fmt.Errorf("kind must be performers or studios")
			}
			if err != nil {
				return jvNull(), err
			}
			sortMatchupRoster(roster)
			items := jvArr()
			for _, e := range roster {
				item := jvObj(
					jvKey("id", jvStr(e.id)),
					jvKey("name", jvStr(e.name)),
					jvKey("library_scenes", jvInt(e.library)),
					jvKey("answers", jvInt(e.answers)),
					jvKey("results", jvStr(e.results)),
					jvKey("last_answered_ms", jvInt(e.lastMs)),
					jvKey("favorite", jvBool(e.favorite)),
					jvKey("value", jvFloat(e.value)),
				)
				if e.place >= 0 {
					item.set("place", jvInt(int64(e.place)))
				}
				if e.hasRating {
					item.set("rating100", jvInt(e.rating))
				}
				items.arr = append(items.arr, item)
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("kind", jvStr(kind)),
				jvKey("min_scenes", jvInt(minScenes)), jvKey("items", items)), nil
		})
}
