package main

import (
	"sort"
	"strings"
	"testing"
)

func moodRangesDB(t *testing.T) dbx {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO source_scene(scene_id,scene_date,source_hash) VALUES
('young','2020-06-01','h'),('older','2020-06-01','h'),('mixed','2020-06-01','h'),
('undated',NULL,'h'),('nobirth','2020-06-01','h'),('empty','2020-06-01','h')`,
		`INSERT INTO source_performer(performer_id,birthdate,gender,source_hash) VALUES
('w20','2000-06-01','FEMALE','h'),('w45','1975-01-01','FEMALE','h'),('m25','1995-01-01','MALE','h'),('x',NULL,'FEMALE','h')`,
		`INSERT INTO scene_performer(scene_id,performer_id) VALUES
('young','w20'),('older','w45'),('mixed','w45'),('mixed','m25'),('undated','w45'),('nobirth','x')`,
		`INSERT INTO source_file(file_id,scene_id,duration_seconds,width,height,available,source_hash) VALUES
('a','young',600,1920,1080,1,'h'),('b','older',2400,1280,720,1,'h'),('c','older',600,3840,2160,0,'h'),
('d','mixed',2400,1280,720,1,'h'),('e','mixed',2400,3840,2160,1,'h'),('f','undated',NULL,NULL,NULL,1,'h')`,
	} {
		mustExecT(t, db, q)
	}
	return db
}

func moodJSON(t *testing.T, fields string) jVal {
	t.Helper()
	mood, err := parseJSON([]byte(`{"id":"m","name":"M","excluded_tags":[]` + fields + `}`))
	if err != nil {
		t.Fatal(err)
	}
	return mood
}

func TestMoodRanges(t *testing.T) {
	db := moodRangesDB(t)
	defer db.Close()
	all := []string{"young", "older", "mixed", "undated", "nobirth", "empty"}
	for _, test := range []struct{ fields, want string }{
		{``, "empty mixed nobirth older undated young"},
		// 20 on the birthday itself; one performer in the range is enough.
		{`,"min_age":20,"max_age":40`, "empty mixed nobirth undated young"},
		{`,"min_age":21`, "empty mixed nobirth older undated"},
		// Her age, not his.
		{`,"min_age":20,"max_age":40,"age_gender":"FEMALE"`, "empty nobirth undated young"},
		{`,"min_minutes":30`, "empty mixed nobirth older undated"},
		{`,"max_minutes":10`, "empty nobirth undated young"},
		// The missing 4K file doesn't count; the available one does.
		{`,"min_height":2160`, "empty mixed nobirth undated"},
		{`,"max_age":40,"min_minutes":30,"min_height":1080`, "empty mixed nobirth undated"},
	} {
		keep, err := moodSceneFilter(db, moodJSON(t, test.fields))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, id := range all {
			if keep(id) {
				got = append(got, id)
			}
		}
		sort.Strings(got)
		if strings.Join(got, " ") != test.want {
			t.Errorf("%s kept %v, want %s", test.fields, got, test.want)
		}
	}
	counts, err := moodCounts(db, moodJSON(t, `,"min_age":20,"max_age":40,"min_height":1080`))
	if err != nil {
		t.Fatal(err)
	}
	if got := counts.marshalCompact(); !strings.Contains(got, `"scenes":6,"matching":5,"unknown":{"age":3,"length":0,"resolution":3}`) {
		t.Fatalf("counts = %s", got)
	}
}

func TestMoodRangeValidation(t *testing.T) {
	for fields, ok := range map[string]bool{
		`,"min_age":20,"max_age":40,"age_gender":"FEMALE","min_minutes":5,"max_minutes":60,"min_height":1080`: true,
		`,"min_age":null,"min_height":0`:   true,
		`,"min_age":41,"max_age":40`:       false,
		`,"min_age":17`:                    false,
		`,"min_age":"20"`:                  false,
		`,"min_minutes":9,"max_minutes":5`: false,
		`,"min_height":700`:                false,
		`,"age_gender":"?"`:                false,
	} {
		if err := validateConfig(jvObj(jvKey("moods", jvArr(moodJSON(t, fields))))); (err == nil) != ok {
			t.Errorf("%s: err = %v", fields, err)
		}
	}
}

// A mood's resolution needs the file details as much as the global floor.
func TestMoodResolutionNeedsFileQuality(t *testing.T) {
	db := moodRangesDB(t)
	defer db.Close()
	for fields, want := range map[string]bool{``: false, `,"min_height":720`: true} {
		mustExecT(t, db, `UPDATE curator_config SET config_json=json_set(config_json, '$.moods', json(?))`, `[`+moodJSON(t, fields).marshalCompact()+`]`)
		if got, err := fileQualityWanted(db); err != nil || got != want {
			t.Errorf("%q wanted = %v (%v)", fields, got, err)
		}
	}
}
