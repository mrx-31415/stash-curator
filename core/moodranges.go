// A mood's ranges: performer age when the scene was made, scene length, and
// the lowest resolution. What Curator can't know (no birthdate, no scene
// date, no file details) is never a reason to hide a scene; those scenes are
// counted instead, so the settings page can say how many there are.
package main

import (
	"database/sql"
	"fmt"
	"time"
)

type moodRanges struct {
	minAge, maxAge         int64 // 0 is no limit
	ageGender              string
	minMinutes, maxMinutes int64
	minHeight              int64
}

var moodAgeGenders = map[string]bool{
	"": true, "FEMALE": true, "MALE": true, "TRANSGENDER_FEMALE": true,
	"TRANSGENDER_MALE": true, "INTERSEX": true, "NON_BINARY": true,
}

func (r moodRanges) hasAge() bool    { return r.minAge > 0 || r.maxAge > 0 }
func (r moodRanges) hasLength() bool { return r.minMinutes > 0 || r.maxMinutes > 0 }

// readMoodRanges reads and checks a mood's ranges; missing ones are off.
func readMoodRanges(mood jVal) (moodRanges, error) {
	var out moodRanges
	for _, field := range []struct {
		key      string
		into     *int64
		low, top int64
	}{
		{"min_age", &out.minAge, 18, 100}, {"max_age", &out.maxAge, 18, 100},
		{"min_minutes", &out.minMinutes, 1, 1440}, {"max_minutes", &out.maxMinutes, 1, 1440},
		{"min_height", &out.minHeight, 0, 2160},
	} {
		value := mood.get(field.key)
		if value.kind == jNull {
			continue
		}
		n, err := pythonIntErr(value)
		if value.kind != jNum || err != nil || n != 0 && (n < field.low || n > field.top) {
			return out, fmt.Errorf("a mood's %s must be a whole number from %d to %d", field.key, field.low, field.top)
		}
		*field.into = n
	}
	if gender := mood.get("age_gender"); gender.kind != jNull {
		if gender.kind != jStr || !moodAgeGenders[gender.s] {
			return out, fmt.Errorf("a mood's age_gender is not a known gender")
		}
		out.ageGender = gender.s
	}
	if out.maxAge > 0 && out.minAge > out.maxAge {
		return out, fmt.Errorf("a mood's lowest age can't be above its highest")
	}
	if out.maxMinutes > 0 && out.minMinutes > out.maxMinutes {
		return out, fmt.Errorf("a mood's shortest length can't be above its longest")
	}
	known := false
	for _, choice := range minVideoHeightChoices {
		known = known || choice == out.minHeight
	}
	if !known {
		return out, fmt.Errorf("a mood's min_height must be 0, 480, 720, 1080 or 2160")
	}
	return out, nil
}

type rangeVerdict int8

const (
	rangeUnknown rangeVerdict = iota // nothing to judge by: kept
	rangeOutside
	rangeInside
)

// moodRangeFacts holds each scene's verdict per range in use. A scene absent
// from a map is unknown there.
type moodRangeFacts struct {
	age, length, resolution map[string]rangeVerdict
}

func (f moodRangeFacts) keeps(id string) bool {
	return f.age[id] != rangeOutside && f.length[id] != rangeOutside && f.resolution[id] != rangeOutside
}

func loadMoodRangeFacts(db dbx, ranges moodRanges) (moodRangeFacts, error) {
	var facts moodRangeFacts
	var err error
	if ranges.hasAge() {
		if facts.age, err = moodAges(db, ranges); err != nil {
			return facts, err
		}
	}
	if ranges.hasLength() || ranges.minHeight > 0 {
		facts.length, facts.resolution, err = moodFiles(db, ranges)
	}
	return facts, err
}

// ageOn is the whole years between two YYYY-MM-DD dates.
func ageOn(birthdate, date string) (int64, bool) {
	born, errBorn := time.Parse("2006-01-02", birthdate)
	on, errOn := time.Parse("2006-01-02", date)
	if errBorn != nil || errOn != nil || on.Before(born) {
		return 0, false
	}
	years := int64(on.Year() - born.Year())
	if on.Month() < born.Month() || on.Month() == born.Month() && on.Day() < born.Day() {
		years--
	}
	return years, true
}

// moodAges: one performer in the range is enough (of the chosen gender, when
// there is one). Without that, a performer whose age or gender is missing
// leaves the scene unknown rather than outside.
func moodAges(db dbx, ranges moodRanges) (map[string]rangeVerdict, error) {
	rows, err := db.Query(`SELECT s.scene_id, COALESCE(s.scene_date, ''), sp.performer_id IS NOT NULL,
COALESCE(p.birthdate, ''), COALESCE(p.gender, '')
FROM source_scene s LEFT JOIN scene_performer sp ON sp.scene_id=s.scene_id
LEFT JOIN source_performer p ON p.performer_id=sp.performer_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	inside, unknown, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var id, date, birthdate, gender string
		var performer bool
		if err := rows.Scan(&id, &date, &performer, &birthdate, &gender); err != nil {
			return nil, err
		}
		seen[id] = true
		if ranges.ageGender != "" && gender != "" && gender != ranges.ageGender {
			continue
		}
		age, known := ageOn(birthdate, date)
		if !performer || !known || ranges.ageGender != "" && gender == "" {
			unknown[id] = true
		} else if age >= ranges.minAge && (ranges.maxAge == 0 || age <= ranges.maxAge) {
			inside[id] = true
		}
	}
	out := make(map[string]rangeVerdict, len(seen))
	for id := range seen {
		switch {
		case inside[id]:
			out[id] = rangeInside
		case !unknown[id]:
			out[id] = rangeOutside
		}
	}
	return out, rows.Err()
}

// moodFiles judges length and resolution: one available file that fits is
// enough.
func moodFiles(db dbx, ranges moodRanges) (length, resolution map[string]rangeVerdict, err error) {
	rows, err := db.Query(`SELECT scene_id, duration_seconds, width, height FROM source_file WHERE available=1`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	length, resolution = map[string]rangeVerdict{}, map[string]rangeVerdict{}
	for rows.Next() {
		var id string
		var seconds sql.NullFloat64
		var width, height sql.NullInt64
		if err := rows.Scan(&id, &seconds, &width, &height); err != nil {
			return nil, nil, err
		}
		if ranges.hasLength() && seconds.Valid && seconds.Float64 > 0 {
			fits := seconds.Float64 >= float64(ranges.minMinutes*60) &&
				(ranges.maxMinutes == 0 || seconds.Float64 <= float64(ranges.maxMinutes*60))
			length[id] = max(length[id], verdictOf(fits))
		}
		if ranges.minHeight > 0 && width.Valid && height.Valid {
			resolution[id] = max(resolution[id], verdictOf(meetsMinHeight(width, height, ranges.minHeight)))
		}
	}
	return length, resolution, rows.Err()
}

func verdictOf(fits bool) rangeVerdict {
	if fits {
		return rangeInside
	}
	return rangeOutside
}

// moodCounts: how many library scenes a mood lets through, and how many of
// those it only keeps because a detail is missing.
func moodCounts(db dbx, mood jVal) (jVal, error) {
	filter, err := moodSceneFilter(db, mood)
	if err != nil {
		return jvNull(), err
	}
	ranges, err := readMoodRanges(mood)
	if err != nil {
		return jvNull(), err
	}
	facts, err := loadMoodRangeFacts(db, ranges)
	if err != nil {
		return jvNull(), err
	}
	rows, err := db.Query(`SELECT scene_id FROM source_scene`)
	if err != nil {
		return jvNull(), err
	}
	defer rows.Close()
	var scenes, matching, age, length, resolution int64
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return jvNull(), err
		}
		scenes++
		if !filter(id) {
			continue
		}
		matching++
		if ranges.hasAge() && facts.age[id] == rangeUnknown {
			age++
		}
		if ranges.hasLength() && facts.length[id] == rangeUnknown {
			length++
		}
		if ranges.minHeight > 0 && facts.resolution[id] == rangeUnknown {
			resolution++
		}
	}
	return jvObj(
		jvKey("schema_version", jvInt(apiSchemaVersion)),
		jvKey("scenes", jvInt(scenes)),
		jvKey("matching", jvInt(matching)),
		jvKey("unknown", jvObj(jvKey("age", jvInt(age)), jvKey("length", jvInt(length)), jvKey("resolution", jvInt(resolution)))),
	), rows.Err()
}

func opGetMoodCounts(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_mood_counts", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		config, err := sidecarConfig(db)
		if err != nil {
			return jvNull(), err
		}
		mood, id := selectedMood(config.get("config"), requestedMoodID(payload.get("args")))
		if id == "" {
			return jvNull(), fmt.Errorf("unknown mood")
		}
		return moodCounts(db, mood)
	})
}
