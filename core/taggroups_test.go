package main

import "testing"

func TestConfirmedTagCandidatesSkipPerformerTraits(t *testing.T) {
	item := func(name string, describes bool) jVal {
		metadata := jvObj(jvKey("tag_id", jvStr(name)), jvKey("role_reason", jvStr("stashdb_stable_id:x")))
		if describes {
			metadata.set("describes_performer", jvBool(true))
		}
		return jvObj(jvKey("feature_id", jvStr(name)), jvKey("name", jvStr("tag:"+name)), jvKey("metadata", metadata))
	}
	got := confirmedTagCandidates(jvArr(item("act", false), item("trait", true)))
	if len(got.arr) != 1 || got.arr[0].get("feature_id").asString() != "act" {
		t.Fatalf("a performer trait must not be a Stretch candidate: %s", got.marshalCompact())
	}
}

func TestTagGroupNameKey(t *testing.T) {
	same := [][2]string{
		{"Blond Hair", "Blonde Hair (Female)"},
		{"Brown Hair", "Brown Hair (Female)"},
		{"Tattoos", "Tattoo"},
		{"Goth", "Goth Girl"},
		{"Average Body", "Average Female Body"},
		{"Stockings", "Nylons"},
		{"Sci-Fi", "Sci Fi"},
	}
	for _, pair := range same {
		if tagGroupNameKey(pair[0]) != tagGroupNameKey(pair[1]) {
			t.Errorf("%q and %q should fold together", pair[0], pair[1])
		}
	}
	apart := [][2]string{
		{"Nuru", "Nuru Massage"},
		{"Threesome", "Threesome (BGG)"},
		{"Brown Hair (Male)", "Brown Hair (Female)"},
		{"Male Teacher", "Teacher"},
		{"Shorts", "Short Woman"},
		{"Older Man / Younger Woman", "Older Woman / Younger Man"},
	}
	for _, pair := range apart {
		if tagGroupNameKey(pair[0]) == tagGroupNameKey(pair[1]) {
			t.Errorf("%q and %q should stay apart", pair[0], pair[1])
		}
	}
	if tagGroupNameKey("Glass") != "glass" || tagGroupNameKey("Female") != "" {
		t.Errorf("unexpected folding")
	}
	if !tagGroupNested("Nuru", "Nuru Massage") || tagGroupNested("Cowgirl", "Missionary") || tagGroupNested("Goth", "Goth Girl") {
		t.Errorf("unexpected nesting")
	}
}

func TestNormalizeTagGroupState(t *testing.T) {
	state := normalizeTagGroupState(tagGroupState{
		Groups:  [][]string{{"a", "b", "a"}, {"b", "c"}, {"d"}},
		NotSame: [][2]string{{"z", "y"}, {"y", "z"}, {"x", "x"}},
	})
	if len(state.Groups) != 1 || len(state.Groups[0]) != 2 {
		t.Fatalf("groups: %v", state.Groups)
	}
	if len(state.NotSame) != 1 || state.NotSame[0] != [2]string{"y", "z"} {
		t.Fatalf("not same: %v", state.NotSame)
	}
}
