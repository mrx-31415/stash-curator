package main

// publishContent is the part of a model build's scene features that lane
// classification (blind spots) and ordering (content vectors) need after
// scoring: every scene that has features, and each scene's content-family
// features in name order. The build hands it over when it releases the full
// feature set, so those stages don't reload and re-parse the features from
// the artifact (issue #214 keeps the full set from living through
// publication; this subset is what the stages used to reload anyway).
type publishContent struct {
	sceneIDs []string                      // every scene with any feature
	byScene  map[string][]storedFeature    // content family only, by name
	known    map[string]map[string]float64 // name -> value by scene, when still in memory
}

// newPublishContent keeps the content features of modelStoredFeatures'
// result, which is ordered by family then name within each scene: the content
// features lie together, so each scene's are a part of its slice and nothing
// is copied while the full set is still alive.
func newPublishContent(sceneFeatures map[string][]storedFeature) *publishContent {
	content := &publishContent{
		sceneIDs: make([]string, 0, len(sceneFeatures)),
		byScene:  make(map[string][]storedFeature, len(sceneFeatures)),
	}
	for _, sceneID := range sortedStringKeys(sceneFeatures) {
		features := sceneFeatures[sceneID]
		content.sceneIDs = append(content.sceneIDs, sceneID)
		start := 0
		for start < len(features) && features[start].family != "content" {
			start++
		}
		end := start
		for end < len(features) && features[end].family == "content" {
			end++
		}
		if end > start {
			content.byScene[sceneID] = features[start:end:end]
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
		vector := c.known[sceneID]
		names := make([]string, 0, len(features))
		if vector == nil {
			vector = make(map[string]float64, len(features))
			for _, feature := range features {
				vector[feature.name] = feature.value
			}
		}
		for _, feature := range features {
			names = append(names, feature.name)
		}
		vectors[sceneID] = vector
		order[sceneID] = names
	}
	return vectors, order
}
