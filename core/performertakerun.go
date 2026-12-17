package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The performer take writer's progress, kept in performer_take_run so the
// settings page and her own page can say what is being written, what comes
// next and roughly when.

type performerTakeRun struct {
	stage     string
	ids       []string
	done      int
	freeBytes int64
	seconds   float64 // per performer, bio and take; 0 = not measured yet
	updatedAt int64
	active    bool // the job is running
}

// notePerformerTakeRun records a stage. A failure to write it is only
// logged: progress must never cost a take.
func notePerformerTakeRun(db dbx, stage string, ids []string, done int, freeBytes int64, seconds float64) {
	if ids == nil {
		ids = []string{}
	}
	list, _ := json.Marshal(ids)
	var free, pace any
	if freeBytes > 0 {
		free = freeBytes
	}
	if seconds > 0 {
		pace = seconds
	}
	if _, err := db.Exec(`INSERT INTO performer_take_run
(run_id, stage, performer_ids_json, done, free_bytes, seconds_per_performer, updated_at_ms) VALUES (1, ?, ?, ?, ?, ?, ?)
ON CONFLICT(run_id) DO UPDATE SET stage=excluded.stage, performer_ids_json=excluded.performer_ids_json, done=excluded.done,
free_bytes=excluded.free_bytes, seconds_per_performer=coalesce(excluded.seconds_per_performer, seconds_per_performer),
updated_at_ms=excluded.updated_at_ms`, stage, string(list), done, free, pace, nowMs()); err != nil {
		warnLog(fmt.Sprintf("Could not note performer take progress: %v", err))
	}
}

func loadPerformerTakeRun(db dbx) (performerTakeRun, error) {
	var run performerTakeRun
	var list string
	var free sql.NullInt64
	var seconds sql.NullFloat64
	err := db.QueryRow(`SELECT stage, performer_ids_json, done, free_bytes, seconds_per_performer, updated_at_ms
FROM performer_take_run WHERE run_id = 1`).Scan(&run.stage, &list, &run.done, &free, &seconds, &run.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return run, nil
	}
	if err != nil {
		return run, err
	}
	_ = json.Unmarshal([]byte(list), &run.ids)
	run.freeBytes, run.seconds = free.Int64, seconds.Float64
	if run.stage == "model" || run.stage == "bios" || run.stage == "takes" {
		// A job that was killed leaves its stage behind.
		run.active, err = scanExists(db, `SELECT 1 FROM curator_job WHERE job_type = ? AND state = 'running' AND started_at_ms <= ?`, sceneHooksTask, run.updatedAt)
	}
	return run, err
}

// performerBioShare: how much of a performer's writing time the bio takes.
const performerBioShare = 0.4

// secondsUntil estimates when the performer at index k of the batch is
// done; 0 when there's no pace to go by.
func (run performerTakeRun) secondsUntil(k int) int64 {
	if !run.active || run.seconds <= 0 {
		return 0
	}
	n := float64(len(run.ids))
	left := 0.0
	switch run.stage {
	case "takes":
		left = float64(k+1-run.done) * (1 - performerBioShare)
	case "bios":
		left = (n-float64(run.done))*performerBioShare + float64(k+1)*(1-performerBioShare)
	default:
		left = n*performerBioShare + float64(k+1)*(1-performerBioShare)
	}
	// Time already spent on the current one, at most what it should take.
	spent := min(float64(nowMs()-run.updatedAt)/1000, run.seconds*(1-performerBioShare))
	return int64(max(left*run.seconds-spent, 5))
}

// performerTakeQueue says where one performer stands: "writing" (her take
// now), "batch" (in this batch, with how many before her) or "waiting" (for
// the next one). Only for performers whose take is asked for or in the batch.
func performerTakeQueue(run performerTakeRun, id string, requested bool) jVal {
	if run.active {
		for k, other := range run.ids {
			if other != id || run.stage == "takes" && k < run.done {
				continue
			}
			ahead := k
			if run.stage == "takes" {
				ahead -= run.done
			}
			out := jvObj(jvKey("state", jvStr("batch")), jvKey("ahead", jvInt(int64(ahead))))
			if run.stage == "takes" && ahead == 0 {
				out.set("state", jvStr("writing"))
			}
			if seconds := run.secondsUntil(k); seconds > 0 {
				out.set("seconds", jvInt(seconds))
			}
			return out
		}
	}
	if !requested {
		return jvNull()
	}
	out := jvObj(jvKey("state", jvStr("waiting")), jvKey("batch_running", jvBool(run.active)))
	if run.stage == "memory" {
		out.set("low_memory", jvBool(true))
	}
	return out
}

// opGetPerformerTakeProgress is the overview for the settings page: how many
// of the performers Curator writes for have a take, and what's happening.
func opGetPerformerTakeProgress(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_performer_take_progress", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		return performerTakeProgress(db)
	})
}

func performerTakeProgress(db dbx) (jVal, error) {
	out := jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)))
	enabled, err := performerTakeSettings(db)
	if err != nil {
		return jvNull(), err
	}
	out.set("enabled", jvBool(enabled))
	if !enabled {
		return out, nil
	}
	targets, _, err := performerTakeTargets(db)
	if err != nil {
		return jvNull(), err
	}
	type state struct {
		current, hasTake bool
	}
	have := map[string]state{}
	facts, err := performerFactSettings(db)
	if err != nil {
		return jvNull(), err
	}
	current := performerTakeWriterNow(facts)
	rows, err := db.Query(`SELECT performer_id, writer, bio IS NOT NULL OR EXISTS
(SELECT 1 FROM performer_fact f WHERE f.performer_id = performer_take.performer_id) FROM performer_take WHERE written_at_ms > 0`)
	if err != nil {
		return jvNull(), err
	}
	defer rows.Close()
	for rows.Next() {
		var id, writer string
		var hasTake bool
		if err := rows.Scan(&id, &writer, &hasTake); err != nil {
			return jvNull(), err
		}
		have[id] = state{writer == current, hasTake}
	}
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	// Written: up to date. Older: shown, but due for a rewrite by the new
	// writer. Empty: up to date without a usable take.
	var written, older, empty int64
	for _, id := range targets {
		s, ok := have[id]
		switch {
		case !ok:
		case !s.current:
			older++
		case !s.hasTake:
			empty++
		default:
			written++
		}
	}
	out.set("total", jvInt(int64(len(targets))))
	out.set("written", jvInt(written))
	out.set("older", jvInt(older))
	out.set("empty", jvInt(empty))
	out.set("requested", jvInt(scanInt(db, `SELECT count(*) FROM performer_take WHERE requested_at_ms IS NOT NULL`)))

	run, err := loadPerformerTakeRun(db)
	if err != nil {
		return jvNull(), err
	}
	if run.active {
		batch := jvObj(jvKey("stage", jvStr(run.stage)), jvKey("done", jvInt(int64(run.done))), jvKey("total", jvInt(int64(len(run.ids)))))
		if run.done < len(run.ids) {
			var name string
			_ = db.QueryRow(`SELECT name FROM source_performer WHERE performer_id = ?`, run.ids[run.done]).Scan(&name)
			batch.set("name", jvStr(name))
		}
		if seconds := run.secondsUntil(len(run.ids) - 1); seconds > 0 {
			batch.set("seconds", jvInt(seconds))
		}
		out.set("batch", batch)
		return out, nil
	}
	if run.stage == "memory" {
		out.set("low_memory", jvObj(jvKey("free_bytes", jvInt(run.freeBytes)), jvKey("needed_bytes", jvInt(performerTakeMinFree))))
	}
	if checked := scanInt(db, `SELECT checked_at_ms FROM performer_take_check WHERE check_id = 1`); checked > 0 {
		out.set("next_look_at_ms", jvInt(checked+performerTakeCheckInterval))
	}
	return out, nil
}

// performerTakePace: seconds per performer, from a stage's start and how
// many it finished.
func performerTakePace(started time.Time, done int) float64 {
	if done == 0 {
		return 0
	}
	return time.Since(started).Seconds() / float64(done)
}
