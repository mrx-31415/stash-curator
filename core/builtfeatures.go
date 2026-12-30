package main

import "strings"

// builtFeatures are the features of a build that has just made them: the
// scoring takes them from memory while their file is written, instead of
// waiting for the file and reading it back.
type builtFeatures struct {
	scenes   map[string][]storedFeature
	profiles map[string]*performerProfile
	// finish waits for the file and makes it the current one. It must be
	// called once, also when the scoring failed.
	finish func() error
}

// newBuiltFeatures takes the features in stored order, with their ids, and
// gives what modelStoredFeatures and readProfiles read from the file.
func newBuiltFeatures(features []featureRow) *builtFeatures {
	built := &builtFeatures{scenes: map[string][]storedFeature{}, profiles: map[string]*performerProfile{}}
	metadata := map[string]jVal{}
	for start := 0; start < len(features); {
		first := features[start]
		end := start
		for end < len(features) && features[end].entityID == first.entityID && features[end].entityType == first.entityType {
			end++
		}
		if first.entityType == "scene" {
			scene := make([]storedFeature, 0, end-start)
			for _, feature := range features[start:end] {
				shared, seen := metadata[feature.featureID]
				if !seen {
					shared = jvObj()
					if parsed, err := parseJSON([]byte(feature.metadata.marshalSortedKeys())); err == nil {
						shared = parsed
					}
					metadata[feature.featureID] = shared
				}
				scene = append(scene, storedFeature{
					featureID: feature.featureID, family: feature.family, name: feature.name,
					value: feature.value, confidence: feature.confidence, metadata: shared,
				})
			}
			built.scenes[first.entityID] = scene
		} else {
			for _, feature := range features[start:end] {
				if block, ok := strings.CutPrefix(feature.family, "profile:"); ok {
					addProfileValue(built.profiles, first.entityID, block, feature.name, profileValue{feature.value, feature.confidence})
				}
			}
		}
		start = end
	}
	finishProfiles(built.profiles, numericBlocks)
	return built
}

// contentVectors gives each scene's content features by name.
func contentVectors(sceneFeatures map[string][]storedFeature) map[string]map[string]float64 {
	vectors := make(map[string]map[string]float64, len(sceneFeatures))
	for sceneID, features := range sceneFeatures {
		var vector map[string]float64
		for _, feature := range features {
			if feature.family != "content" {
				continue
			}
			if vector == nil {
				vector = make(map[string]float64, len(features))
				vectors[sceneID] = vector
			}
			vector[feature.name] = feature.value
		}
	}
	return vectors
}

// contentRows gives the same rows as readContentRows.
func contentRows(sceneFeatures map[string][]storedFeature) []contentRow {
	count := 0
	for _, features := range sceneFeatures {
		count += len(features)
	}
	rows := make([]contentRow, 0, count)
	for _, sceneID := range sortedStringKeys(sceneFeatures) {
		for _, feature := range sceneFeatures[sceneID] {
			if feature.family == "content" {
				rows = append(rows, contentRow{entityID: sceneID, featureID: feature.featureID, name: feature.name, value: feature.value})
			}
		}
	}
	return rows
}
