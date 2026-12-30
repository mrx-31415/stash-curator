package main

// publishContent is the part of a model build's scene features that lane
// classification (blind spots) and ordering (content vectors) need after
// scoring: every scene that has features, and each scene's content-family
// features in name order. The build hands it over when it releases the full
// feature set, so those stages don't reload and re-parse the features from
// the artifact (issue #214 keeps the full set from living through
// publication; this subset is what the stages used to reload anyway).
type publishContent struct {
	sceneIDs []string                   // every scene with any feature
	byScene  map[string][]storedFeature // content family only, by name
}

// newPublishContent keeps the content features of modelStoredFeatures'
// result, which is ordered by family then name within each scene. It filters
// each scene's slice in place, reusing its array, so taking the subset
// allocates nothing new while the full set is still alive: the caller must
// not use sceneFeatures afterwards.
func newPublishContent(sceneFeatures map[string][]storedFeature) *publishContent {
	content := &publishContent{
		sceneIDs: make([]string, 0, len(sceneFeatures)),
		byScene:  make(map[string][]storedFeature, len(sceneFeatures)),
	}
	for _, sceneID := range sortedStringKeys(sceneFeatures) {
		features := sceneFeatures[sceneID]
		content.sceneIDs = append(content.sceneIDs, sceneID)
		kept := features[:0]
		for _, feature := range features {
			if feature.family == "content" {
				kept = append(kept, feature)
			}
		}
		if len(kept) > 0 {
			content.byScene[sceneID] = kept
		}
	}
	return content
}

// vectors mirrors sceneContentVectors for the given scenes: name -> value,
// and the names in order.
func (c *publishContent) vectors(sceneIDs map[string]bool) (map[string]map[string]float64, map[string][]string) {
	vectors := make(map[string]map[string]float64, len(sceneIDs))
	order := make(map[string][]string, len(sceneIDs))
	for sceneID := range sceneIDs {
		features := c.byScene[sceneID]
		if len(features) == 0 {
			continue
		}
		vector := make(map[string]float64, len(features))
		names := make([]string, 0, len(features))
		for _, feature := range features {
			vector[feature.name] = feature.value
			names = append(names, feature.name)
		}
		vectors[sceneID] = vector
		order[sceneID] = names
	}
	return vectors, order
}
