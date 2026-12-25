package main

func requestedMoodID(args jVal) string {
	if args.has("mood_id") {
		return argsString(args, "mood_id", "")
	}
	if args.get("together_mode").truthy() {
		return "together"
	}
	return ""
}

func selectedMood(config jVal, id string) (jVal, string) {
	for _, mood := range config.get("moods").arr {
		if mood.get("id").asString() == id {
			return mood, id
		}
	}
	return jvNull(), ""
}

// moodSceneFilter keeps scenes with none of the mood's excluded tags and all
// of its included ones, or any of them when included_match is "any". A tag
// counts with its descendants either way. Its ranges (moodranges.go) apply too.
func moodSceneFilter(db dbx, mood jVal) (func(string) bool, error) {
	blocked, err := scenesWithTags(db, mood.get("excluded_tags").arr)
	if err != nil {
		return nil, err
	}
	var required []map[string]bool
	included := mood.get("included_tags").arr
	if mood.get("included_match").asString() == "any" && len(included) > 0 {
		// Any one of the tags is enough: one set holding all their scenes.
		scenes, err := scenesWithTags(db, included)
		if err != nil {
			return nil, err
		}
		required = append(required, scenes)
	} else {
		for _, tag := range included {
			scenes, err := scenesWithTags(db, []jVal{tag})
			if err != nil {
				return nil, err
			}
			required = append(required, scenes)
		}
	}
	ranges, err := readMoodRanges(mood)
	if err != nil {
		return nil, err
	}
	facts, err := loadMoodRangeFacts(db, ranges)
	if err != nil {
		return nil, err
	}
	return func(id string) bool {
		if blocked[id] || !facts.keeps(id) {
			return false
		}
		for _, scenes := range required {
			if !scenes[id] {
				return false
			}
		}
		return true
	}, nil
}

// scenesWithTags finds the scenes with any of the tags or their descendants.
// Descendants are resolved from current metadata on every request. UNION
// deduplicates shared descendants and terminates even with cyclic tag parents.
func scenesWithTags(db dbx, tags []jVal) (map[string]bool, error) {
	scenes := make(map[string]bool)
	if len(tags) == 0 {
		return scenes, nil
	}
	args := make([]any, len(tags))
	for i, tag := range tags {
		args[i] = tag.get("id").asString()
	}
	rows, err := db.Query(`WITH RECURSIVE wanted(tag_id) AS (
SELECT tag_id FROM source_tag WHERE tag_id IN (`+inClause(len(args))+`)
UNION SELECT tp.tag_id FROM tag_parent tp JOIN wanted w ON tp.parent_tag_id=w.tag_id
) SELECT DISTINCT st.scene_id FROM scene_tag st JOIN wanted w ON st.tag_id=w.tag_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		scenes[id] = true
	}
	return scenes, rows.Err()
}

func validMoodTags(tags jVal) bool {
	if tags.kind != jArr || len(tags.arr) > 50 {
		return false
	}
	for _, tag := range tags.arr {
		if tag.kind != jObj || tag.get("id").kind != jStr || tag.get("id").s == "" || tag.get("name").kind != jStr || tag.get("name").s == "" {
			return false
		}
	}
	return true
}
