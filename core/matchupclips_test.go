package main

import (
	"strings"
	"testing"
)

func TestMatchupClipsLeaveOutTaggedScenes(t *testing.T) {
	db, _ := openTempDB(t)
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO source_tag(tag_id,name,source_hash) VALUES ('comp','Compilation','h'),('best','Best of','h'),('hat','Hat','h'),('scarf','Scarf','h')`)
	exec(`INSERT INTO tag_parent VALUES ('best','comp')`)
	exec(`INSERT INTO source_studio(studio_id,name,source_hash) VALUES ('s1','One','h')`)
	exec(`INSERT INTO source_performer(performer_id,name,source_hash) VALUES ('a','A','h'),('b','B','h'),('only','Only','h')`)
	for _, scene := range []struct{ id, performer, tags string }{
		{"1", "a", "comp"}, {"2", "a", "best"}, {"3", "a", "hat"}, {"4", "a", ""},
		{"5", "only", "comp"}, {"6", "only", "comp scarf"},
	} {
		exec(`INSERT INTO source_scene(scene_id,studio_id,source_hash) VALUES (?,'s1','h')`, scene.id)
		exec(`INSERT INTO source_file(file_id,scene_id,available,source_hash) VALUES (?,?,1,'h')`, "f"+scene.id, scene.id)
		exec(`INSERT INTO scene_performer(scene_id,performer_id) VALUES (?,?)`, scene.id, scene.performer)
		for _, tag := range strings.Fields(scene.tags) {
			exec(`INSERT INTO scene_tag(scene_id,tag_id) VALUES (?,?)`, scene.id, tag)
		}
	}
	// A performer's or marker's own tag says nothing about the whole scene.
	exec(`INSERT INTO scene_tag(scene_id,tag_id,provenance) VALUES ('4','comp','marker')`)

	clips := func(side jVal) string {
		var ids []string
		for _, clip := range side.get("examples").arr {
			if clip.kind == jObj {
				clip = clip.get("scene_id")
			}
			ids = append(ids, clip.asString())
		}
		return strings.Join(ids, " ")
	}
	check := func(what string, side jVal, own int64, err error, wantClips string, wantOwn int64) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got := clips(side); got != wantClips || own != wantOwn || pythonInt(side.get("own_scenes")) != wantOwn {
			t.Errorf("%s: clips %q of %d own scenes, want %q of %d", what, got, own, wantClips, wantOwn)
		}
	}
	sides := func(want map[string]string) {
		t.Helper()
		hidden, err := matchupHiddenScenes(db)
		if err != nil {
			t.Fatal(err)
		}
		side, own, err := matchupSide(db, matchupCandidate{performerID: "a"}, "b", 0, hidden)
		check("performer", side, own, err, want["a"], 4)
		side, own, err = matchupSide(db, matchupCandidate{performerID: "only"}, "b", 0, hidden)
		check("performer with nothing else", side, own, err, want["only"], 2)
		side, own, err = studioSide(db, matchupCandidate{performerID: "s1"}, 0, hidden)
		check("studio", side, own, err, want["s1"], 6)
		hat, scarf, comp := &tagMatchupTag{tagID: "hat"}, &tagMatchupTag{tagID: "scarf"}, &tagMatchupTag{tagID: "comp"}
		side, own, err = tagMatchupSide(db, hat, scarf, nil, nil, hidden, "")
		check("tag", side, own, err, want["hat"], 1)
		side, own, err = tagMatchupSide(db, comp, hat, nil, nil, hidden, "")
		check("the left-out tag itself", side, own, err, want["comp"], 3)
	}

	sides(map[string]string{"a": "1 2 3 4", "only": "5 6", "s1": "1 2 3 4", "hat": "3", "comp": "1 5 6"})
	exec(`UPDATE curator_config SET config_json=?`, `{"matchup_excluded_tags":[{"id":"comp","name":"Compilation"}]}`)
	sides(map[string]string{"a": "3 4", "only": "5 6", "s1": "3 4", "hat": "3", "comp": "1 5 6"})

	// A marker clip from a left-out scene goes too.
	exec(`INSERT INTO scene_tag(scene_id,tag_id) VALUES ('1','hat')`)
	exec(`INSERT INTO scene_marker(marker_id,scene_id,seconds,primary_tag_id,source_hash) VALUES ('m1','1',5,'hat','h')`)
	hidden, err := matchupHiddenScenes(db)
	if err != nil {
		t.Fatal(err)
	}
	side, own, err := tagMatchupSide(db, &tagMatchupTag{tagID: "hat"}, &tagMatchupTag{tagID: "scarf"}, nil, nil, hidden, "")
	check("tag with a marker", side, own, err, "3", 2)
}

func TestPerformersWithOnlyTaggedScenesCanBeLeftOut(t *testing.T) {
	db, _ := openTempDB(t)
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO source_tag(tag_id,name,source_hash) VALUES ('comp','Compilation','h')`)
	exec(`INSERT INTO source_performer(performer_id,name,source_hash) VALUES ('both','Both','h'),('only','Only','h'),('gone','Gone','h')`)
	// gone's one untagged scene has no file any more.
	for _, scene := range []struct {
		id, performer string
		tagged        bool
		available     int
	}{{"1", "both", true, 1}, {"2", "both", false, 1}, {"3", "only", true, 1}, {"4", "only", true, 1}, {"5", "gone", true, 1}, {"6", "gone", false, 0}} {
		exec(`INSERT INTO source_scene(scene_id,source_hash) VALUES (?,'h')`, scene.id)
		exec(`INSERT INTO source_file(file_id,scene_id,available,source_hash) VALUES (?,?,?,'h')`, "f"+scene.id, scene.id, scene.available)
		exec(`INSERT INTO scene_performer(scene_id,performer_id) VALUES (?,?)`, scene.id, scene.performer)
		if scene.tagged {
			exec(`INSERT INTO scene_tag(scene_id,tag_id) VALUES (?,'comp')`, scene.id)
		}
	}
	check := func(config, wantLeftOut, wantRoster string) {
		t.Helper()
		exec(`UPDATE curator_config SET config_json=?`, config)
		hidden, err := matchupHiddenScenes(db)
		if err != nil {
			t.Fatal(err)
		}
		leftOut, err := matchupLeftOutPerformers(db, hidden)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(sortedStringKeys(leftOut), " "); got != wantLeftOut {
			t.Errorf("%s: left out %q, want %q", config, got, wantLeftOut)
		}
		roster, err := performerRoster(db, 1)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, e := range roster {
			ids[e.id] = true
		}
		if got := strings.Join(sortedStringKeys(ids), " "); got != wantRoster {
			t.Errorf("%s: roster %q, want %q", config, got, wantRoster)
		}
	}
	tags := `"matchup_excluded_tags":[{"id":"comp","name":"Compilation"}]`
	check(`{`+tags+`}`, "", "both gone only")
	check(`{"matchup_skip_excluded_performers":true}`, "", "both gone only")
	check(`{`+tags+`,"matchup_skip_excluded_performers":true}`, "gone only", "both")

	leftOut := map[string]bool{"only": true}
	if got := strings.Join(withoutLeftOut([]string{"only", "both"}, leftOut), " "); got != "both" {
		t.Errorf("opponents %q", got)
	}
	if got := strings.Join(withoutLeftOut([]string{"only"}, leftOut), " "); got != "only" {
		t.Errorf("a match under way lost its opponent: %q", got)
	}
}

func TestMatchupExcludedTagsAreChecked(t *testing.T) {
	tag := jvObj(jvKey("id", jvStr("1")), jvKey("name", jvStr("Compilation")))
	if err := validateConfig(jvObj(jvKey("matchup_excluded_tags", jvArr(tag)))); err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(jvObj(jvKey("matchup_skip_excluded_performers", jvStr("yes")))); err == nil {
		t.Error("accepted text for a switch")
	}
	for _, bad := range []jVal{jvStr("1"), jvArr(jvStr("1")), jvArr(jvObj(jvKey("id", jvStr("1"))))} {
		if err := validateConfig(jvObj(jvKey("matchup_excluded_tags", bad))); err == nil {
			t.Errorf("accepted %s", bad.marshalCompact())
		}
	}
}
