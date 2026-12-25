// Thumbs on scenes outside the lanes (a scene's own page, Viewing history):
// get_scene_thumbs reads the current one, set_scene_thumb changes it.
package main

import (
	"context"
	"database/sql"
	"fmt"
)

// activeSceneThumbs lists a scene's thumbs still in force, newest first.
func activeSceneThumbs(db rowQuerier, sceneID string) (ids, types []string, latestMs int64, err error) {
	rows, err := db.Query(`SELECT feedback_id, feedback_type, occurred_at_ms FROM feedback
WHERE scene_id=? AND feedback_type IN ('thumb_up', 'thumb_down') AND reversed_by_id IS NULL
ORDER BY occurred_at_ms DESC, feedback_id DESC`, sceneID)
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		var at int64
		if err := rows.Scan(&id, &kind, &at); err != nil {
			return nil, nil, 0, err
		}
		latestMs = max(latestMs, at)
		ids = append(ids, id)
		types = append(types, kind)
	}
	return ids, types, latestMs, rows.Err()
}

// setSceneThumb leaves the scene with this one thumb, or none when thumb is
// empty. Earlier thumbs are corrected, never deleted, so Feedback history
// keeps them.
func setSceneThumb(conn *sql.Conn, sceneID, thumb, feedbackID string, now int64) error {
	ids, types, latestMs, err := activeSceneThumbs(connQuerier{conn}, sceneID)
	if err != nil {
		return err
	}
	unchanged := thumb == "" || len(ids) > 0
	for _, kind := range types {
		unchanged = unchanged && kind == thumb
	}
	if unchanged {
		return nil
	}
	// Cards stamp their thumbs with the browser's clock, which can run ahead.
	now = max(now, latestMs)
	for i, id := range ids {
		correction, replacement := fmt.Sprintf("%s:%d", feedbackID, i), jvNull()
		if i == 0 && thumb != "" {
			correction, replacement = feedbackID, jvStr(thumb)
		}
		if err := correctFeedbackEntry(conn, id, correction, replacement, now); err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		if _, err := conn.ExecContext(context.Background(), `
INSERT INTO feedback(feedback_id, scene_id, feedback_type, occurred_at_ms, payload_json)
VALUES (?, ?, ?, ?, '{}')`, feedbackID, sceneID, thumb, now); err != nil {
			return err
		}
		if err := applyFeedback(conn, feedbackEntry{feedbackID: feedbackID, sceneID: sceneID, feedbackType: thumb, occurredAtMs: now}); err != nil {
			return err
		}
	}
	return coordinatorRequest(conn, "direct_feedback", now)
}

func opGetSceneThumbs(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_scene_thumbs", func(settings jVal) (jVal, error) {
		ids := payload.get("args").get("scene_ids")
		if !isList(ids) {
			return jvNull(), fmt.Errorf("scene_ids must be a list")
		}
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		thumbs := jvObj()
		for _, id := range ids.arr {
			sceneID := pythonStrOrEmpty(id)
			_, types, _, err := activeSceneThumbs(db, sceneID)
			if err != nil {
				return jvNull(), err
			}
			if len(types) > 0 {
				thumbs.set(sceneID, jvStr(types[0]))
			}
		}
		return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("thumbs", thumbs)), nil
	})
}

func opSetSceneThumb(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "set_scene_thumb", func(settings jVal) (jVal, error) {
		args := payload.get("args")
		sceneID := pythonStrOrEmpty(args.get("scene_id"))
		feedbackID := pythonStrOrEmpty(args.get("feedback_id"))
		thumb := pythonStrOrEmpty(args.get("thumb"))
		if sceneID == "" || feedbackID == "" {
			return jvNull(), fmt.Errorf("scene_id and feedback_id are required")
		}
		if thumb != "" && thumb != "thumb_up" && thumb != "thumb_down" {
			return jvNull(), fmt.Errorf("unknown thumb: %s", thumb)
		}
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		ensureAutoWorker(pluginDir, payload, settings, db)
		if err := withTxn(db, func(conn *sql.Conn) error {
			return setSceneThumb(conn, sceneID, thumb, feedbackID, nowMs())
		}); err != nil {
			return jvNull(), err
		}
		result := jvNull()
		if thumb != "" {
			result = jvStr(thumb)
		}
		return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("scene_id", jvStr(sceneID)), jvKey("thumb", result)), nil
	})
}
