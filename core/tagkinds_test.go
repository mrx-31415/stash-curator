package main

import (
	"testing"
	"time"
)

func tagKindsFixture(t *testing.T) dbx {
	t.Helper()
	db, _ := openTempDB(t)
	t.Cleanup(func() { db.Close() })
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(`
INSERT INTO source_tag(tag_id,name,source_hash) VALUES
 ('massage','Massage','1'),('blowjob','Blowjob','2'),('leggings','Leggings','3'),
 ('milf','MILF','4'),('office','Office','5'),('flow','[Workflow: done]','6'),
 ('doggy','Doggy Style','7'),('acts','Acts','8'),('blonde','Blonde','9'),('noise','Noise','10');
INSERT INTO tag_parent(tag_id,parent_tag_id) VALUES ('doggy','acts');
INSERT INTO taxonomy_snapshot VALUES ('snap','https://stashdb.org/graphql',1,4,5);
INSERT INTO application_meta VALUES ('taxonomy_snapshot_id','snap');
INSERT INTO taxonomy_category VALUES
 ('snap','c-acts','Acts','ACTION',NULL),('snap','c-cloth','Clothing','PEOPLE',NULL),
 ('snap','c-age','Age Group','PEOPLE',NULL),('snap','c-themes','Themes','SCENE',NULL);
INSERT INTO tag_taxonomy_match(local_tag_id,snapshot_id,external_tag_id,external_category_id,match_method,confidence) VALUES
 ('massage','snap','x1','c-acts','name',1),('blowjob','snap','x2','c-acts','name',1),
 ('leggings','snap','x3','c-cloth','name',1),('milf','snap','x4','c-age','name',1),
 ('office','snap','x5','c-themes','name',1);
UPDATE curator_config SET config_json='{"ignored_tags": "Noise"}' WHERE singleton=1;`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestTagKindsFollowDefaultsInOrder(t *testing.T) {
	db := tagKindsFixture(t)
	kinds, err := resolveTagKinds(db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"massage":  tagKindTheme,     // StashDB says Acts; the default list says theme
		"blowjob":  tagKindAct,       // StashDB Acts
		"leggings": tagKindClothing,  // StashDB Clothing
		"milf":     tagKindLook,      // StashDB Age Group
		"office":   tagKindTheme,     // StashDB Themes
		"flow":     tagKindTechnical, // workflow name rule
		"doggy":    tagKindAct,       // under a local parent named like a category
		"blonde":   tagKindLook,      // name describes the performer
		"noise":    tagKindIgnore,    // the Ignored tags setting
	}
	for tagID, kind := range want {
		if kinds[tagID].kind != kind {
			t.Errorf("%s: got %q (%s), want %q", tagID, kinds[tagID].kind, kinds[tagID].reason, kind)
		}
	}
	// A StashDB category without its own kind is named, not called a guess.
	if got := kinds["office"].reason; got != "StashDB: Themes" {
		t.Errorf("office reason %q, want StashDB: Themes", got)
	}
}

func TestTagKindChoiceWinsForTheMapAndRecommendations(t *testing.T) {
	db := tagKindsFixture(t)
	if _, err := db.Exec(`INSERT INTO application_meta VALUES ('tag_kind_overrides',
'{"kinds": {"blowjob": "theme", "office": "ignore", "milf": "nonsense"}}')`); err != nil {
		t.Fatal(err)
	}
	kinds, err := resolveTagKinds(db)
	if err != nil {
		t.Fatal(err)
	}
	if kinds["blowjob"].kind != tagKindTheme || kinds["office"].kind != tagKindIgnore {
		t.Fatalf("choices not applied: %v", kinds)
	}
	if kinds["milf"].kind != tagKindLook {
		t.Fatalf("an unknown kind must fall back to the default: %v", kinds["milf"])
	}
	roles, err := resolveTagRoles(db, featureIgnoredTags(db))
	if err != nil {
		t.Fatal(err)
	}
	for tagID, role := range map[string]string{"blowjob": "content", "office": "ignored", "noise": "ignored", "massage": "content"} {
		if roles[tagID].role != role {
			t.Errorf("%s: role %q (%s), want %q", tagID, roles[tagID].role, roles[tagID].reason, role)
		}
	}
	before, err := featureSourceFingerprint(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE application_meta SET value='{"kinds": {}}' WHERE key='tag_kind_overrides'`); err != nil {
		t.Fatal(err)
	}
	after, err := featureSourceFingerprint(db)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("a choice must change the feature fingerprint")
	}
}

// With a choice saved, listing tags also resolves the defaults. The sidecar
// has one connection, so that must not run while the tag rows are open.
func TestTagKindsListWithAChoiceOnOneConnection(t *testing.T) {
	db := tagKindsFixture(t)
	if _, err := db.Exec(`INSERT INTO application_meta VALUES ('tag_kind_overrides', '{"kinds":{"office":"look"}}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO source_scene(scene_id, source_hash) VALUES ('s1', 'h');
INSERT INTO scene_tag(scene_id, tag_id, provenance) VALUES ('s1', 'office', 'scene')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := tagKindsPayload(db)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("listing tag kinds with a saved choice hung")
	}
}
