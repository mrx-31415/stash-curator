// What one person answered in Curator, as a small file that moves with them:
// saved by Curator in Stash, read by Curator in Alcova (alcova.go).
//
// It has Stash's numbers for things and no names. Only answers the model
// learns from are in it, and none that were taken back. What belongs to finding
// new things elsewhere (Similar, Expand, Hunt, Whisparr) stays behind.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	answersFormat = 1
	answersFile   = "brought.json"
)

// answerTable is one kind of answer: its columns, and which of them name
// something in the library.
type answerTable struct {
	table, columns, where string
	// Column to kind. A row whose thing isn't there is left out; "?" allows none.
	things map[string]string
}

var answerTables = []answerTable{
	{"direct_tag_preference", "tag_id, preference_id, value, blocked, occurred_at_ms", "value IS NOT NULL OR blocked=1", map[string]string{"tag_id": "tag"}},
	{"feedback", "feedback_id, scene_id, feedback_type, value, occurred_at_ms",
		"reversed_by_id IS NULL AND feedback_type IN ('thumb_up', 'thumb_down', 'curation_rating', 'impact_correction')", map[string]string{"scene_id": "scene"}},
	{"performer_matchup", "matchup_id, left_performer_id, right_performer_id, outcome, occurred_at_ms", "1", map[string]string{"left_performer_id": "performer", "right_performer_id": "performer"}},
	{"tag_matchup", "matchup_id, left_tag_id, right_tag_id, outcome, occurred_at_ms", "1", map[string]string{"left_tag_id": "tag", "right_tag_id": "tag"}},
	{"studio_matchup", "matchup_id, left_studio_id, right_studio_id, outcome, occurred_at_ms", "1", map[string]string{"left_studio_id": "studio", "right_studio_id": "studio"}},
	{"scene_reason_answer", "answer_id, scene_id, polarity, flipped, flip_strength, occurred_at_ms", "1", map[string]string{"scene_id": "scene"}},
	{"scene_reason", "answer_id, subject_type, subject_id", "1", map[string]string{"subject_id": "subject_type"}},
	{"viewing_rule", "rule_id, scene_id, started_at_ms, ended_at_ms, choice, reason, created_at_ms", "1", map[string]string{"scene_id": "scene?"}},
}

type answersKept struct {
	Format  int                `json:"curator_answers"`
	SavedAt int64              `json:"saved_at_ms"`
	Answers map[string][][]any `json:"answers"`
}

func (t answerTable) list() []string { return strings.Split(t.columns, ", ") }

// answersSave reads the answers. It changes nothing.
func answersSave(db rowQuerier, now int64) (answersKept, error) {
	out := answersKept{answersFormat, now, map[string][][]any{}}
	for _, t := range answerTables {
		rows, err := db.Query(fmt.Sprintf(`SELECT %s FROM %s WHERE %s ORDER BY 1, 2`, t.columns, t.table, t.where))
		if err != nil {
			return out, fmt.Errorf("%s: %v", t.table, err)
		}
		kept, err := answerRows(rows, len(t.list()))
		if err != nil {
			return out, fmt.Errorf("%s: %v", t.table, err)
		}
		out.Answers[t.table] = kept
	}
	return out, nil
}

func answerRows(rows *sql.Rows, width int) ([][]any, error) {
	defer rows.Close()
	kept := [][]any{}
	for rows.Next() {
		row, into := make([]any, width), make([]any, width)
		for i := range row {
			into[i] = &row[i]
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		for i := range row {
			if text, ok := row[i].([]byte); ok {
				row[i] = string(text)
			}
		}
		kept = append(kept, row)
	}
	return kept, rows.Err()
}

// answersCount says how many answers there are, by what people call them.
func answersCount(kept answersKept) map[string]int {
	return map[string]int{
		"tags":     len(kept.Answers["direct_tag_preference"]),
		"scenes":   len(kept.Answers["feedback"]) + len(kept.Answers["scene_reason_answer"]),
		"matchups": len(kept.Answers["performer_matchup"]) + len(kept.Answers["tag_matchup"]) + len(kept.Answers["studio_matchup"]),
	}
}

func opSaveAnswers(pluginDir string, payload jVal) (jVal, error) {
	db, err := openAPISidecar(pluginDir, payload, pluginSettings(payload))
	if err != nil {
		return jvNull(), err
	}
	defer db.Close()
	kept, err := answersSave(db, time.Now().UnixMilli())
	if err != nil {
		return jvNull(), err
	}
	text, err := json.Marshal(kept)
	if err != nil {
		return jvNull(), err
	}
	counts, err := json.Marshal(answersCount(kept))
	if err != nil {
		return jvNull(), err
	}
	return parseJSON([]byte(fmt.Sprintf(`{"counts":%s,"file":%s}`, counts, text)))
}

// answersBring puts the answers this person brought in the sidecar, under
// Alcova's numbers. lib is attached. It says how many it used and how many
// were about things that aren't here.
func answersBring(conn *sql.Conn, store string) (used, missing int, err error) {
	ctx := context.Background()
	for i := len(answerTables) - 1; i >= 0; i-- {
		if t := answerTables[i].table; t != "direct_tag_preference" { // Alcova's own are in there.
			if _, err := conn.ExecContext(ctx, `DELETE FROM `+t); err != nil {
				return 0, 0, fmt.Errorf("%s: %v", t, err)
			}
		}
	}
	text, err := os.ReadFile(filepath.Join(store, answersFile))
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var brought answersKept
	decoder := json.NewDecoder(strings.NewReader(string(text)))
	decoder.UseNumber()
	if err := decoder.Decode(&brought); err != nil || brought.Format == 0 {
		return 0, 0, errors.New("the file with answers isn't one that Curator saved")
	}
	if brought.Format != answersFormat {
		return 0, 0, fmt.Errorf("the file with answers has format %d, and this version of Curator reads %d", brought.Format, answersFormat)
	}
	here, err := stashNumbers(conn)
	if err != nil {
		return 0, 0, err
	}
	for _, t := range answerTables {
		columns := t.list()
		insert := fmt.Sprintf(`INSERT OR IGNORE INTO %s(%s) VALUES(%s)`, t.table, t.columns, strings.TrimSuffix(strings.Repeat("?,", len(columns)), ","))
		if t.table == "scene_reason" { // Only for answers that are here.
			insert = `INSERT OR IGNORE INTO scene_reason(answer_id, subject_type, subject_id) SELECT ?1, ?2, ?3 WHERE EXISTS (SELECT 1 FROM scene_reason_answer WHERE answer_id=?1)`
		}
		for _, row := range brought.Answers[t.table] {
			if len(row) != len(columns) {
				return 0, 0, errors.New("the file with answers is damaged")
			}
			there := true
			for i, column := range columns {
				if number, ok := row[i].(json.Number); ok {
					row[i] = number.String()
				}
				kind := t.things[column]
				if kind == "" {
					continue
				}
				if kind == "subject_type" {
					kind = strings.TrimPrefix(fmt.Sprint(row[1]), "missing_")
				}
				if strings.HasSuffix(kind, "?") {
					if row[i] == nil {
						continue
					}
					kind = strings.TrimSuffix(kind, "?")
				}
				number, ok := here[kind+" "+fmt.Sprint(row[i])]
				there = there && ok
				row[i] = number
			}
			own := t.table != "scene_reason" && t.table != "viewing_rule"
			if !there {
				if own {
					missing++
				}
				continue
			}
			result, err := conn.ExecContext(ctx, insert, row...)
			if err != nil {
				return 0, 0, fmt.Errorf("%s: %v", t.table, err)
			}
			if n, err := result.RowsAffected(); err == nil && own {
				used += int(n)
			}
		}
	}
	_, err = conn.ExecContext(ctx, `INSERT OR IGNORE INTO direct_tag_preference_history(preference_id, tag_id, value, occurred_at_ms, blocked)
SELECT preference_id, tag_id, value, occurred_at_ms, blocked FROM direct_tag_preference`)
	return used, missing, err
}

// stashNumbers has what each thing's number in Stash is here. Copies of Alcova's
// library made before it told have none.
func stashNumbers(conn *sql.Conn) (map[string]string, error) {
	ctx := context.Background()
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM lib.sqlite_master WHERE name='stash_ids'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("this version of Alcova doesn't say what things were called in Stash: update it to use the answers")
	}
	rows, err := conn.QueryContext(ctx, `SELECT kind, stash_id, CAST(item AS TEXT) FROM lib.stash_ids`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	here := map[string]string{}
	for rows.Next() {
		var kind, stash, item string
		if err := rows.Scan(&kind, &stash, &item); err != nil {
			return nil, err
		}
		here[kind+" "+stash] = item
	}
	return here, rows.Err()
}
