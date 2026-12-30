package main

import "fmt"

// matchupHiddenScenes finds the scenes a matchup leaves out of its clips: those
// tagged with a "matchup_excluded_tags" tag or one of its descendants. Only the
// scene's own tags count, not those of its performers or markers.
func matchupHiddenScenes(db dbx) (map[string]bool, error) {
	config, err := sidecarConfig(db)
	if err != nil {
		return nil, err
	}
	tags := config.get("config").get("matchup_excluded_tags").arr
	hidden := map[string]bool{}
	if len(tags) == 0 {
		return hidden, nil
	}
	ids := make([]string, len(tags))
	for i, tag := range tags {
		ids[i] = tag.get("id").asString()
	}
	scenes, err := stringColumnArgs(db, `WITH RECURSIVE wanted(tag_id) AS (
SELECT value FROM json_each(?)
UNION SELECT tp.tag_id FROM tag_parent tp JOIN wanted w ON tp.parent_tag_id = w.tag_id
) SELECT DISTINCT st.scene_id FROM scene_tag st JOIN wanted w ON st.tag_id = w.tag_id WHERE st.provenance = 'scene'`, jsonIDs(ids))
	if err != nil {
		return nil, err
	}
	for _, id := range scenes {
		hidden[id] = true
	}
	return hidden, nil
}

// withoutHidden drops the hidden scenes, keeping the order.
func withoutHidden[T any](scenes []T, hidden map[string]bool, id func(T) string) []T {
	if len(hidden) == 0 {
		return scenes
	}
	var kept []T
	for _, scene := range scenes {
		if !hidden[id(scene)] {
			kept = append(kept, scene)
		}
	}
	return kept
}

// matchupClips drops the hidden scenes from a side's clips, unless that would
// leave it with none: a clip you'd rather not see beats an empty card.
func matchupClips[T any](scenes []T, hidden map[string]bool, id func(T) string) []T {
	if kept := withoutHidden(scenes, hidden, id); len(kept) > 0 {
		return kept
	}
	return scenes
}

// matchupLeftOutPerformers finds the performers matchups don't bring up: with
// "matchup_skip_excluded_performers" on, those whose available scenes are all
// hidden ones (see matchupHiddenScenes). Asking for one by name still works.
func matchupLeftOutPerformers(db dbx, hidden map[string]bool) (map[string]bool, error) {
	leftOut := map[string]bool{}
	if len(hidden) == 0 {
		return leftOut, nil
	}
	config, err := sidecarConfig(db)
	if err != nil {
		return nil, err
	}
	if !config.get("config").get("matchup_skip_excluded_performers").truthy() {
		return leftOut, nil
	}
	rows, err := db.Query(`SELECT sp.performer_id, sp.scene_id FROM scene_performer sp
WHERE EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = sp.scene_id AND f.available = 1)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shown := map[string]bool{}
	for rows.Next() {
		var performerID, sceneID string
		if err := rows.Scan(&performerID, &sceneID); err != nil {
			return nil, err
		}
		if !hidden[sceneID] {
			shown[performerID] = true
			delete(leftOut, performerID)
		} else if !shown[performerID] {
			leftOut[performerID] = true
		}
	}
	return leftOut, rows.Err()
}

// withoutLeftOut drops left-out opponents, unless they are the only ones: a
// match already under way still gets its answer.
func withoutLeftOut(opponents []string, leftOut map[string]bool) []string {
	if kept := withoutHidden(opponents, leftOut, func(id string) string { return id }); len(kept) > 0 {
		return kept
	}
	return opponents
}

func validateMatchupExcludedTags(values jVal) error {
	if v := values.get("matchup_skip_excluded_performers"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("matchup_skip_excluded_performers must be true or false")
	}
	if tags := values.get("matchup_excluded_tags"); tags.kind != jNull && !validMoodTags(tags) {
		return fmt.Errorf("matchup_excluded_tags must be a list of at most 50 tags with an id and a name")
	}
	return nil
}
