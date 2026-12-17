package main

import (
	"database/sql"
	"strings"
)

// What the notes card shows beside the text: her most played scenes, one
// never played to try next, and links to what her scenes lean on. Read when
// the card loads, so it follows what the user plays.

func performerTakeLayout(db dbx, id, suggestID, themeNames string) (jVal, error) {
	layout := jvObj()
	scenes := jvArr()
	rows, err := db.Query(`SELECT s.scene_id, coalesce(s.title, ''), coalesce(s.details, ''), coalesce(c.play_count, 0),
coalesce((SELECT max(f.duration_seconds) FROM source_file f WHERE f.scene_id = s.scene_id), 0)
FROM scene_performer sp JOIN source_scene s ON s.scene_id = sp.scene_id
LEFT JOIN counted_scene_play c ON c.scene_id = s.scene_id
WHERE sp.performer_id = ? AND coalesce(s.title, '') <> '' AND (coalesce(c.play_count, 0) > 0 OR s.scene_id = ?)
ORDER BY 4 DESC, s.scene_id`, id, suggestID)
	if err != nil {
		return layout, err
	}
	defer rows.Close()
	var suggestion *jVal
	var title, details string
	for rows.Next() {
		var sceneID, name, text string
		var plays int64
		var seconds float64
		if err := rows.Scan(&sceneID, &name, &text, &plays, &seconds); err != nil {
			return layout, err
		}
		scene := jvObj(jvKey("scene_id", jvStr(sceneID)), jvKey("title", jvStr(name)), jvKey("plays", jvInt(plays)))
		if seconds > 0 {
			scene.set("seconds", jvInt(int64(seconds)))
		}
		switch {
		case plays == 0:
			suggestion, title, details = &scene, name, text
		case len(scenes.arr) < performerTakeScenes && !sceneHookMinor.MatchString(name):
			scenes.arr = append(scenes.arr, scene)
		}
	}
	if err := rows.Err(); err != nil {
		return layout, err
	}
	rows.Close() // the sidecar has one connection
	layout.set("scenes", scenes)
	if suggestion != nil {
		if premise := performerScenePremise(db, suggestID, title, details); premise != "" {
			suggestion.set("premise", jvStr(premise))
			layout.set("suggestion", *suggestion)
		}
	}
	themes, err := performerTakeThemes(db, themeNames)
	layout.set("themes", themes)
	return layout, err
}

// performerTakeThemes: links to the tags her scenes lean on.
func performerTakeThemes(db dbx, names string) (jVal, error) {
	themes := jvArr()
	if names == "" {
		return themes, nil
	}
	for _, name := range firstN(strings.Split(names, ", "), 4) {
		var tag string
		err := db.QueryRow(`SELECT tag_id FROM source_tag WHERE name = ? ORDER BY tag_id LIMIT 1`, name).Scan(&tag)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return themes, err
		}
		themes.arr = append(themes.arr, jvObj(jvKey("tag_id", jvStr(tag)), jvKey("name", jvStr(name))))
	}
	return themes, nil
}
