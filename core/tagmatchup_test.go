package main

import "testing"

// One close loss puts a tag below the line only a little; several losses
// to tags around the line settle it.
func TestTagMatchupBelowGrowsWithPicks(t *testing.T) {
	anchors := map[string]float64{"line": 0, "a": 0, "b": 0, "c": 0, "d": 0}
	sureOf := func(answers []matchupAnswer) float64 {
		offsets, spread := tagMatchupFit(answers, anchors)
		place := map[string]float64{}
		for id, v := range anchors {
			place[id] = v + offsets[id]
			if _, ok := spread[id]; !ok {
				spread[id] = tagMatchupSpread(v)
			}
		}
		return tagMatchupBelow(place, spread, "line")["a"]
	}
	one := sureOf([]matchupAnswer{{left: "a", right: "b", leftScore: 0}})
	several := sureOf([]matchupAnswer{
		{left: "a", right: "b", leftScore: 0},
		{left: "a", right: "c", leftScore: 0},
		{left: "a", right: "d", leftScore: 0},
		{left: "a", right: "line", leftScore: 0},
		{left: "a", right: "b", leftScore: 0},
	})
	if one <= 0 || one >= 0.5 {
		t.Fatalf("one close loss: sure = %.2f, want a small share", one)
	}
	if several <= 0.8 {
		t.Fatalf("five losses: sure = %.2f, want settled", several)
	}
	// The line's own tag is above the line, however unsure its place.
	if got := tagMatchupBelow(anchors, map[string]float64{"line": 0.2}, "line")["line"]; got != 0 {
		t.Fatalf("line tag itself: %.2f", got)
	}
}

func TestTagMatchupGroupListOffersBigEnoughCategories(t *testing.T) {
	tags := []*tagMatchupTag{
		{tagID: "a", category: "PEOPLE/Hair"}, {tagID: "b", category: "PEOPLE/Hair"}, {tagID: "c", category: "PEOPLE/Hair"},
		{tagID: "d", category: "ACTION/Acts"}, {tagID: "e", category: "ACTION/Acts"},
	}
	list, err := tagMatchupGroupList(nil, tags, map[string]map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.arr) != 1 || list.arr[0].get("name").asString() != "Hair" || list.arr[0].get("count").asString() != "3" {
		t.Fatalf("groups = %v", list)
	}
}
