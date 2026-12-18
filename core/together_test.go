package main

import (
	"strings"
	"testing"
)

func TestNamedMoodMigrationAndSelection(t *testing.T) {
	db, _ := openTempDB(t)
	defer db.Close()
	if _, err := queryMigrationStatus(db); err != nil {
		t.Fatal(err)
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations {
		if migration.version < 38 {
			if err := migrateOne(db, migration, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	legacy := `{"page_size":12,"together_excluded_tags":[{"id":"parent","name":"Parent"}]}`
	if _, err := db.Exec(`UPDATE curator_config SET config_json=?`, legacy); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db, 2); err != nil {
		t.Fatal(err)
	}
	config, err := sidecarConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.get("config")
	selected, id := selectedMood(cfg, "together")
	tags := selected.get("excluded_tags")
	if id != "together" || len(tags.arr) != 1 || tags.arr[0].get("id").s != "parent" || pythonInt(cfg.get("page_size")) != 12 {
		t.Fatalf("migration lost settings: %s", config.marshalCompact())
	}
	_, id = selectedMood(cfg, "deleted")
	if id != "" {
		t.Fatal("deleted mood stayed active")
	}
	if err := validateConfig(jvObj(jvKey("moods", jvArr()))); err != nil {
		t.Fatal(err)
	}
	mood := cfg.get("moods").arr[0]
	if err := validateConfig(jvObj(jvKey("moods", jvArr(mood, mood)))); err == nil {
		t.Fatal("duplicate mood accepted")
	}
}

func TestTogetherDescendants(t *testing.T) {
	db, _ := openTempDB(t)
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO source_tag(tag_id,name,source_hash) VALUES ('parent','Parent','h'),('child','Child','h'),('grandchild','Grandchild','h'),('other','Other','h')`,
		`INSERT INTO tag_parent VALUES ('child','parent'),('grandchild','child'),('parent','grandchild')`,
		`INSERT INTO source_scene(scene_id,source_hash) VALUES ('direct','h'),('nested','h'),('allowed','h')`,
		`INSERT INTO scene_tag(scene_id,tag_id) VALUES ('direct','parent'),('nested','grandchild'),('allowed','other')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	tags := jvArr(jvObj(jvKey("id", jvStr("parent")), jvKey("name", jvStr("Parent"))))
	blocked, err := scenesWithTags(db, tags.arr)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocked) != 2 || !blocked["direct"] || !blocked["nested"] || blocked["allowed"] {
		t.Fatalf("blocked: %v", blocked)
	}
	empty, err := scenesWithTags(db, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty: %v, %v", empty, err)
	}
	if err := validateConfig(jvObj(jvKey("together_excluded_tags", tags))); err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(jvObj(jvKey("together_excluded_tags", jvArr(jvStr("parent"))))); err == nil {
		t.Fatal("invalid tag accepted")
	}
}

func TestMoodRequiresEveryIncludedTag(t *testing.T) {
	db, _ := openTempDB(t)
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO source_tag(tag_id,name,source_hash) VALUES ('sport','Sport','h'),('hockey','Hockey','h'),('night','Night','h'),('golf','Golf','h')`,
		`INSERT INTO tag_parent VALUES ('hockey','sport'),('golf','sport')`,
		`INSERT INTO source_scene(scene_id,source_hash) VALUES ('both','h'),('sport-only','h'),('night-only','h'),('golf-night','h'),('none','h')`,
		`INSERT INTO scene_tag(scene_id,tag_id) VALUES ('both','hockey'),('both','night'),('sport-only','sport'),('night-only','night'),('golf-night','golf'),('golf-night','night')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	tag := func(id string) jVal { return jvObj(jvKey("id", jvStr(id)), jvKey("name", jvStr(id))) }
	mood := func(excluded, included jVal) jVal {
		return jvObj(jvKey("id", jvStr("m")), jvKey("name", jvStr("M")), jvKey("excluded_tags", excluded), jvKey("included_tags", included))
	}
	anyOf := func(excluded, included jVal) jVal {
		m := mood(excluded, included)
		m.set("included_match", jvStr("any"))
		return m
	}
	for name, test := range map[string]struct {
		mood jVal
		want string
	}{
		"none required":        {mood(jvArr(), jvArr()), "both sport-only night-only golf-night none"},
		"child counts":         {mood(jvArr(), jvArr(tag("sport"))), "both sport-only golf-night"},
		"all are required":     {mood(jvArr(), jvArr(tag("sport"), tag("night"))), "both golf-night"},
		"exclusion still wins": {mood(jvArr(tag("golf")), jvArr(tag("sport"), tag("night"))), "both"},
		"deleted tag":          {mood(jvArr(), jvArr(tag("gone"))), ""},
		"any is enough":        {anyOf(jvArr(), jvArr(tag("sport"), tag("night"))), "both sport-only night-only golf-night"},
		"any still excludes":   {anyOf(jvArr(tag("golf")), jvArr(tag("sport"), tag("night"))), "both sport-only night-only"},
		"any of nothing":       {anyOf(jvArr(), jvArr()), "both sport-only night-only golf-night none"},
	} {
		keep, err := moodSceneFilter(db, test.mood)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, id := range []string{"both", "sport-only", "night-only", "golf-night", "none"} {
			if keep(id) {
				got = append(got, id)
			}
		}
		if strings.Join(got, " ") != test.want {
			t.Errorf("%s: got %v, want %s", name, got, test.want)
		}
		if err := validateConfig(jvObj(jvKey("moods", jvArr(test.mood)))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := validateConfig(jvObj(jvKey("moods", jvArr(mood(jvArr(), jvArr(jvStr("sport"))))))); err == nil {
		t.Error("invalid required tag accepted")
	}
	for _, match := range []jVal{jvStr("some"), jvInt(1)} {
		m := mood(jvArr(), jvArr())
		m.set("included_match", match)
		if err := validateConfig(jvObj(jvKey("moods", jvArr(m)))); err == nil {
			t.Errorf("included_match %s accepted", match.marshalCompact())
		}
	}
}
