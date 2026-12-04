package main

import (
	"reflect"
	"sort"
	"testing"
)

// The in-memory content handed to the publish stages must match what they
// used to reload: every scene with features (for blind-spot base rates) and
// each scene's content features in name order, as sceneContentVectors reads
// them.
func TestPublishContentMatchesTheReloadedFeatures(t *testing.T) {
	f := func(family, name string, value float64) storedFeature {
		return storedFeature{featureID: family + ":" + name, family: family, name: name, value: value, metadata: jvObj()}
	}
	features := map[string][]storedFeature{
		"s1": {f("content", "a", 0.5), f("content", "b", -0.25), f("performer_identity", "performer:7", 1)},
		"s2": {f("studio", "studio:3", 1)},
		"s3": {f("content", "c", 1)},
	}
	content := newPublishContent(features)
	ids := append([]string(nil), content.sceneIDs...)
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"s1", "s2", "s3"}) {
		t.Fatalf("scene ids = %v", ids)
	}
	if _, ok := content.byScene["s2"]; ok {
		t.Fatal("a scene without content features kept an entry")
	}
	vectors, order := content.vectors(map[string]bool{"s1": true, "s2": true, "missing": true})
	if !reflect.DeepEqual(vectors, map[string]map[string]float64{"s1": {"a": 0.5, "b": -0.25}}) {
		t.Fatalf("vectors = %v", vectors)
	}
	if !reflect.DeepEqual(order, map[string][]string{"s1": {"a", "b"}}) {
		t.Fatalf("order = %v", order)
	}
}
