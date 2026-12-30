package main

import (
	"fmt"
	"math"
	"reflect"
	"testing"
)

// Go walks a map in a random order and a sum of floats depends on the order,
// so a build that sums over a map gives slightly different scores, and with
// them other ties, each time.
func TestTheSameDataGivesTheSameBuild(t *testing.T) {
	base := map[string]map[string]float64{"1": {}}
	frequency := map[string]int64{}
	metadata := map[string]jVal{}
	for i := range 60 {
		tag := fmt.Sprint(i)
		base["1"][tag] = 1 / float64(i%7+1)
		frequency[tag] = int64(i*i%97 + 1)
		metadata[tag] = jvObj()
	}
	candidates := func() []*greedyCandidate {
		var out []*greedyCandidate
		for i := range 40 {
			c := &greedyCandidate{sceneID: fmt.Sprint(i), lane: "stretch", laneValue: 0.5, content: map[string]float64{}}
			for j := range 20 {
				name := fmt.Sprintf("tag:%d", (i*j+j)%31)
				if _, had := c.content[name]; !had {
					c.contentOrder = append(c.contentOrder, name)
				}
				c.content[name] = math.Sqrt(float64(i%5+j+1)) / 9
			}
			out = append(out, c)
		}
		return out
	}
	order := func() []string {
		var out []string
		for _, entry := range buildOrdering("stretch", candidates(), true) {
			out = append(out, fmt.Sprintf("%s %v", entry.candidate.sceneID, entry.utility))
		}
		return out
	}
	rows, ordering := sceneFeatureRows("1", base, frequency, metadata, 1000), order()
	if len(rows) != 60 || len(ordering) != 40 {
		t.Fatalf("got %d rows and %d places", len(rows), len(ordering))
	}
	for range 100 {
		if again := sceneFeatureRows("1", base, frequency, metadata, 1000); !reflect.DeepEqual(rows, again) {
			t.Fatal("the features differ from one build to the next")
		}
		if again := order(); !reflect.DeepEqual(ordering, again) {
			t.Fatalf("the order differs from one build to the next:\n%v\n%v", ordering, again)
		}
	}
}
