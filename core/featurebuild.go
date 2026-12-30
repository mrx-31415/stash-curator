// Feature build — a port of curator/features/builder.py's FeatureBuilder:
// the deterministic feature-version derivation, tag-role resolution, scene
// and performer feature construction, and the artifact/sidecar publication.
// The published feature artifact and the sidecar tag_role /
// tag_taxonomy_match / feature_build rows must be byte-identical to Python's.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Feature-config constants mirroring FeatureConfig defaults (config.py).
const (
	markerWeight = 0.45
	parentWeight = 0.35
	idfStrength  = 0.5
	idfCap       = 2.5
	oneOffPrior  = 2.0
)

// featureRow mirrors features/builder.py _Feature.
type featureRow struct {
	entityType string
	entityID   string
	family     string
	name       string
	value      float64
	confidence float64
	metadata   jVal
	featureID  string // set by featurePublish
}

// performerProfileJSON packs each performer's profile:* feature rows into one
// compact JSON object, {block: {name: [value, confidence]}}, so query-time
// readers load one row per performer instead of hundreds. features must be
// sorted by (entity type, entity id, family, name); the output is
// [performer id, json] pairs in that order, byte-identical to the Python
// builder's json.dumps.
func performerProfileJSON(features []featureRow) [][2]string {
	var result [][2]string
	var current string
	var profile jVal
	flush := func() {
		if current != "" {
			result = append(result, [2]string{current, profile.marshalCompact()})
		}
	}
	for _, feature := range features {
		if feature.entityType != "performer" || !strings.HasPrefix(feature.family, "profile:") {
			continue
		}
		if feature.entityID != current {
			flush()
			current, profile = feature.entityID, jvObj()
		}
		block := strings.TrimPrefix(feature.family, "profile:")
		if n := len(profile.obj); n == 0 || profile.obj[n-1].key != block {
			profile.obj = append(profile.obj, jvKey(block, jvObj()))
		}
		values := &profile.obj[len(profile.obj)-1].val
		values.obj = append(values.obj, jvKey(feature.name,
			jvArr(jvFloat(feature.value), jvFloat(feature.confidence))))
	}
	flush()
	return result
}

// fingerprintTable mirrors features/builder._fingerprint_table: rows are
// JSON-encoded in batches of 1000 with ensure_ascii=False.
func fingerprintTable(db dbx, digest interface{ Write([]byte) (int, error) }, label, statement string) error {
	if _, err := digest.Write([]byte(label + "\x00")); err != nil {
		return err
	}
	batch := jvArr()
	flush := func() error {
		if len(batch.arr) == 0 {
			return nil
		}
		if _, err := digest.Write([]byte(batch.marshalCompactUTF8())); err != nil {
			return err
		}
		batch = jvArr()
		return nil
	}
	rows, err := db.Query(statement)
	if err != nil {
		return err
	}
	for rows.Next() {
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return err
		}
		values := make([]any, len(columns))
		scanned := make([]any, len(columns))
		for i := range columns {
			scanned[i] = &values[i]
		}
		if err := rows.Scan(scanned...); err != nil {
			rows.Close()
			return err
		}
		row := jvArr()
		for _, value := range values {
			row.arr = append(row.arr, fingerprintValue(value))
		}
		batch.arr = append(batch.arr, row)
		if len(batch.arr) == 1_000 {
			if err := flush(); err != nil {
				rows.Close()
				return err
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if _, err := digest.Write([]byte("\n")); err != nil {
		return err
	}
	return nil
}

// fingerprintValue maps a scanned SQL value to its Python JSON form
// (str/int/float/None).
func fingerprintValue(value any) jVal {
	switch t := value.(type) {
	case nil:
		return jvNull()
	case string:
		return jvStr(t)
	case []byte:
		return jvStr(string(t))
	case int64:
		return jvInt(t)
	case float64:
		return jvFloat(t)
	case bool:
		return jvBool(t)
	}
	return jvNull()
}

// featureBuildPayload is the feature-build kernel stage input.
type featureBuildPayload struct {
	DB    string `json:"db"`
	NowMs int64  `json:"now_ms"`
	// AttachArtifacts reads the published feature generation through the
	// same temp views a plugin connection uses, for a copy of a compacted
	// sidecar whose feature rows live only in the artifact.
	AttachArtifacts bool `json:"attach_artifacts"`
}

// runFeatureBuild serves the "feature-build" kernel command: run the
// FeatureBuilder pipeline against a writable sidecar and emit the resulting
// feature version as NDJSON, with the per-stage timings, per-stage memory,
// and final peak RSS on the result line (the sweep and CI budget gate read
// them without the profile flag).
func runFeatureBuild() {
	var payload featureBuildPayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		fail("feature-build: invalid payload: %v", err)
	}
	db, err := openDatabase(payload.DB, false, nil)
	if err != nil {
		fail("feature-build: open %s: %v", payload.DB, err)
	}
	defer db.Close()
	if err := migrate(db, payload.NowMs); err != nil {
		fail("feature-build: migrate: %v", err)
	}
	rec := newStageRecorder()
	version, built, err := featureBuild(db, payload.NowMs, featureIgnoredTags(db), rec, func(fraction float64) {
		_ = writeJSONLine(map[string]any{"progress": fraction})
	})
	if err == nil && built != nil {
		err = built.finish()
	}
	if err != nil {
		fail("feature-build: %v", err)
	}
	peak := memSnapshot()
	if err := writeJSONLine(map[string]any{"result": map[string]any{
		"feature_version":  version,
		"reused":           built == nil,
		"stage_timings_ms": rec.timingsMap(),
		"stage_memory":     rec.stageMemoryPlain(),
		"peak_rss_kb":      jvPlain(peak.get("peak_rss_kb")),
	}}); err != nil {
		fail("feature-build: write result: %v", err)
	}
}

// runModelBuild serves the "model-build" kernel command: run the full
// PreferenceModelBuilder pipeline against a writable sidecar and emit the
// model id as NDJSON, with the per-stage timings, per-stage memory, and
// final peak RSS on the result line (the sweep and CI budget gate read them
// without the profile flag).
func runModelBuild() {
	var payload featureBuildPayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		fail("model-build: invalid payload: %v", err)
	}
	db, err := openDatabase(payload.DB, false, nil)
	if err != nil {
		fail("model-build: open %s: %v", payload.DB, err)
	}
	defer db.Close()
	if err := migrate(db, payload.NowMs); err != nil {
		fail("model-build: migrate: %v", err)
	}
	if payload.AttachArtifacts {
		if err := attachActiveArtifacts(db); err != nil {
			fail("model-build: attach artifacts: %v", err)
		}
	}
	result, err := modelBuild(db, payload.NowMs, func(processed, total int) {
		fraction := 1.0
		if total > 0 {
			fraction = float64(processed) / float64(total)
		}
		_ = writeJSONLine(map[string]any{"progress": fraction})
	})
	if err != nil {
		fail("model-build: %v", err)
	}
	peak := memSnapshot()
	if err := writeJSONLine(map[string]any{"result": map[string]any{
		"model_id":         result.modelID,
		"feature_version":  result.featureVersion,
		"reused":           result.reused,
		"scene_count":      result.sceneCount,
		"stage_timings_ms": result.stageTimingsMs,
		"stage_memory":     stageMemoryPlain(result.stageMemory),
		"peak_rss_kb":      jvPlain(peak.get("peak_rss_kb")),
	}}); err != nil {
		fail("model-build: write result: %v", err)
	}
}

// featureSourceFingerprint mirrors FeatureBuilder._source_fingerprint.
func featureSourceFingerprint(db dbx) (string, error) {
	digest := sha256.New()
	// Retire cached feature artifacts that still contain description terms
	// (v1) or were built with case-sensitive tag rules (v2).
	digest.Write([]byte("tags-only-content-v2\x00"))
	for _, spec := range []struct {
		label     string
		statement string
	}{
		{"source_tag", "SELECT tag_id, name FROM source_tag ORDER BY tag_id"},
		{"source_performer", `SELECT performer_id, birthdate, ethnicity, eye_color, hair_color,
       height_cm, weight_kg, measurements, augmentation, tattoos, piercings
FROM source_performer ORDER BY performer_id`},
		{"source_scene", "SELECT scene_id, scene_date, studio_id FROM source_scene ORDER BY scene_id"},
		{"scene_performer", "SELECT scene_id, performer_id FROM scene_performer ORDER BY scene_id, performer_id"},
		{"scene_tag", "SELECT scene_id, tag_id, provenance FROM scene_tag ORDER BY scene_id, tag_id, provenance"},
		{"scene_marker", "SELECT marker_id, scene_id, primary_tag_id FROM scene_marker ORDER BY marker_id"},
		{"marker_tag", "SELECT marker_id, tag_id FROM marker_tag ORDER BY marker_id, tag_id"},
		{"tag_parent", "SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id"},
		{"source_tag_stash_id", "SELECT tag_id, endpoint, stash_id FROM source_tag_stash_id ORDER BY tag_id, endpoint"},
	} {
		if err := fingerprintTable(db, digest, spec.label, spec.statement); err != nil {
			return "", err
		}
	}
	var snapshotID string
	err := db.QueryRow(`SELECT value FROM application_meta WHERE key='taxonomy_snapshot_id'`).Scan(&snapshotID)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if _, err := digest.Write([]byte(fmt.Sprintf("taxonomy_snapshot\x00%s\n", snapshotID))); err != nil {
		return "", err
	}
	if _, err := digest.Write([]byte("taxonomy_category_roles\x00" + categoryRoleFingerprint() + "\n")); err != nil {
		return "", err
	}
	if _, err := digest.Write([]byte("performer_profile\x00" + performerProfileGeneration + "\n")); err != nil {
		return "", err
	}
	traits, err := answeredTraitTagIDs(db)
	if err != nil {
		return "", err
	}
	// Only written when there are any, so libraries without such answers or
	// groups keep their cached features.
	if len(traits) > 0 {
		if _, err := digest.Write([]byte("answered_traits\x00" + strings.Join(sortedStringKeys(traits), ",") + "\n")); err != nil {
			return "", err
		}
	}
	groups, err := readTagGroups(db)
	if err != nil {
		return "", err
	}
	if part := groups.fingerprint(); part != "" {
		if _, err := digest.Write([]byte("tag_groups\x00" + part + "\n")); err != nil {
			return "", err
		}
	}
	kinds, err := readTagKindOverrides(db)
	if err != nil {
		return "", err
	}
	if part := tagKindOverridesFingerprint(kinds); part != "" {
		if _, err := digest.Write([]byte("tag_kinds\x00" + part + "\n")); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// answeredTraitTagIDs mirrors FeatureBuilder._answered_trait_tag_ids: tags
// that describe a performer and carry a non-neutral answer (Never aside).
// Unanswered, who is in a scene is the performer side's job; once the user
// says they lean one way, the tag joins the content features so the answer
// scores scenes like any tag answer.
func answeredTraitTagIDs(db dbx) (map[string]bool, error) {
	rows, err := db.Query(`
SELECT p.tag_id, COALESCE(t.name, '') FROM direct_tag_preference p
JOIN source_tag t ON t.tag_id = p.tag_id
WHERE p.blocked = 0 AND p.value <> 0 ORDER BY p.tag_id`)
	if err != nil {
		return nil, err
	}
	type answered struct{ tagID, name string }
	var tags []answered
	for rows.Next() {
		var tag answered
		if err := rows.Scan(&tag.tagID, &tag.name); err != nil {
			rows.Close()
			return nil, err
		}
		tags = append(tags, tag)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	traits := map[string]bool{}
	if len(tags) == 0 {
		return traits, nil
	}
	index, err := newTaxonomyIndex(db)
	if err != nil {
		return nil, err
	}
	overrides, err := readTagKindOverrides(db)
	if err != nil {
		return nil, err
	}
	for _, tag := range tags {
		match, err := index.resolve(db, tag.tagID, tag.name)
		if err != nil {
			return nil, err
		}
		if withTagKindOverride(resolveTagRole(tag.tagID, tag.name, match), overrides[tag.tagID]).role == "performer_attribute" {
			traits[tag.tagID] = true
		}
	}
	return traits, nil
}

// tagRoleResult mirrors features/tag_roles.py TagRoleResult.
type tagRoleResult struct {
	role     string
	reason   string
	taxonomy taxonomyMatch
}

// tagRules mirror FeatureConfig.tag_rules (config.py), in order.
var tagRules = []struct{ match, pattern, role string }{
	{"prefix", "[Workflow:", "workflow_administrative"},
	{"prefix", "[Technical:", "quality_technical"},
	{"exact", "[Curator: Ignore]", "ignored"},
	{"regex", `\b(?:blonde?|brunette|redhead|black hair|brown hair|dyed hair)\b`, "performer_attribute"},
	{"regex", `\b(?:blue|brown|green|hazel|gr[ae]y) eyes?\b`, "performer_attribute"},
	{"regex", `\b(?:caucasian|asian|latina?|ebony)\b|\b(?:black|white|pale|medium|dark) skin\b`, "performer_attribute"},
	{"regex", `\b(?:big|small|medium|huge|tiny) (?:ass|tits|boobs|breasts)\b`, "performer_attribute"},
	{"regex", `\b(?:fake|natural) (?:tits|boobs|breasts)\b|\baugmentation\b`, "performer_attribute"},
	{"regex", `\b(?:tattoos?|piercings?)\b`, "performer_attribute"},
	{"regex", `^(?:athletic(?: body| woman)?|bubble butt|trimmed)$`, "performer_attribute"},
}

var compiledTagRules = func() []struct {
	match, pattern, role string
	compiled             *regexp.Regexp
} {
	out := make([]struct {
		match, pattern, role string
		compiled             *regexp.Regexp
	}, len(tagRules))
	for i, rule := range tagRules {
		var compiled *regexp.Regexp
		if rule.match == "regex" {
			// Case-insensitive, like the Python rules (re.IGNORECASE).
			compiled = regexp.MustCompile("(?i)" + rule.pattern)
		}
		out[i] = struct {
			match, pattern, role string
			compiled             *regexp.Regexp
		}{rule.match, rule.pattern, rule.role, compiled}
	}
	return out
}()

// resolveTagRole mirrors TagRoleResolver.resolve.
func resolveTagRole(tagID, name string, taxonomy taxonomyMatch) tagRoleResult {
	folded := strings.ToLower(strings.TrimSpace(name))
	for _, rule := range compiledTagRules {
		if rule.match == "regex" {
			continue
		}
		applies := (rule.match == "exact" && folded == strings.ToLower(rule.pattern)) ||
			(rule.match == "prefix" && strings.HasPrefix(folded, strings.ToLower(rule.pattern)))
		if applies {
			return tagRoleResult{rule.role, "configured_" + rule.match + "_rule:" + rule.pattern, taxonomy}
		}
	}
	if taxonomy.role != "" {
		categoryID := taxonomy.externalCategoryID
		if categoryID == "" {
			categoryID = "None"
		}
		return tagRoleResult{taxonomy.role,
			fmt.Sprintf("stashdb_%s:%s", taxonomy.method, categoryID), taxonomy}
	}
	for _, rule := range compiledTagRules {
		if rule.match != "regex" || rule.compiled == nil {
			continue
		}
		if rule.compiled.MatchString(strings.TrimSpace(name)) {
			return tagRoleResult{rule.role, "configured_regex_rule:" + rule.pattern, taxonomy}
		}
	}
	if strings.HasPrefix(strings.TrimSpace(name), "[") && strings.HasSuffix(strings.TrimSpace(name), "]") {
		return tagRoleResult{"workflow_administrative", "bracketed_automation_default", taxonomy}
	}
	return tagRoleResult{"content", "content_default", taxonomy}
}

// resolveTagRoles mirrors FeatureBuilder._resolve_tag_roles. Tags named in
// the Ignored tags setting are ignored, and a user's tag-kind choice wins
// over the defaults, so every reader of tag_role sees both.
func resolveTagRoles(db dbx, ignoredTags []string) (map[string]tagRoleResult, error) {
	index, err := newTaxonomyIndex(db)
	if err != nil {
		return nil, err
	}
	overrides, err := readTagKindOverrides(db)
	if err != nil {
		return nil, err
	}
	ignored := map[string]bool{}
	for _, name := range ignoredTags {
		ignored[name] = true
	}
	type tagRow struct {
		tagID string
		name  string
	}
	rows, err := db.Query(`SELECT tag_id, COALESCE(name, '') AS name FROM source_tag ORDER BY tag_id`)
	if err != nil {
		return nil, err
	}
	var tags []tagRow
	for rows.Next() {
		var tagID, name string
		if err := rows.Scan(&tagID, &name); err != nil {
			rows.Close()
			return nil, err
		}
		tags = append(tags, tagRow{tagID, name})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	roles := make(map[string]tagRoleResult, len(tags))
	for _, tag := range tags {
		match, err := index.resolve(db, tag.tagID, tag.name)
		if err != nil {
			return nil, err
		}
		result := resolveTagRole(tag.tagID, tag.name, match)
		if ignored[tag.name] {
			result = tagRoleResult{"ignored", "configured_ignored_tags", match}
		}
		roles[tag.tagID] = withTagKindOverride(result, overrides[tag.tagID])
	}
	return roles, nil
}

// parseMeasurements mirrors features/measurements.py parse_measurements.
var measurementPattern = regexp.MustCompile(`^\s*(\d{2,3})\s*([A-Za-z]{1,3})?\s*[-/]\s*(\d{2,3}(?:\.\d+)?)\s*[-/]\s*(\d{2,3}(?:\.\d+)?)\s*$`)

// bodyMeasurements mirrors BodyMeasurements on the fields the build needs.
type bodyMeasurements struct {
	bandInches  float64
	cupIndex    float64
	hasCup      bool
	waistInches float64
	hipInches   float64
	waistToHip  float64
	confidence  float64
}

func parseMeasurements(value string) *bodyMeasurements {
	if value == "" {
		return nil
	}
	match := measurementPattern.FindStringSubmatch(value)
	if match == nil {
		return nil
	}
	band, _ := strconv.ParseFloat(match[1], 64)
	waist, _ := strconv.ParseFloat(match[3], 64)
	hips, _ := strconv.ParseFloat(match[4], 64)
	if !(20 <= band && band <= 70) || !(15 <= waist && waist <= 70) || !(20 <= hips && hips <= 80) {
		return nil
	}
	cupRaw := strings.ToUpper(match[2])
	cup, hasCup := cupAliases[cupRaw]
	confidence := 0.95
	if cupRaw == "DD" || cupRaw == "DDD" {
		confidence = 0.85
	}
	if !hasCup {
		confidence = 0.75
	}
	return &bodyMeasurements{
		bandInches:  band,
		cupIndex:    cup,
		hasCup:      hasCup,
		waistInches: waist,
		hipInches:   hips,
		waistToHip:  waist / hips,
		confidence:  confidence,
	}
}

// presenceCategory mirrors features/measurements.py presence_category.
func presenceCategory(value string) string {
	folded := strings.ToLower(strings.TrimSpace(value))
	if folded == "none" || folded == "no" || folded == "n" || folded == "false" {
		return "absent"
	}
	return "present"
}

// sceneFeatures mirrors FeatureBuilder._scene_features.
// sceneFeatureRows constructs the content-family feature rows for one scene
// (the FeatureBuilder._scene_features per-scene body): normalized tag values,
// with confidence from document
// frequency. Every input is a precomputed read-only map, so the scene pass
// is row-independent: fixed-chunk parallel processing yields identical rows.

// newArrivalsIncludeUnorganized reads the runtime New Arrivals organized
// setting from the sidecar config (false when unset or unreadable).
func newArrivalsIncludeUnorganized(db dbx) bool {
	cfg, err := sidecarConfig(db)
	if err != nil {
		return false
	}
	return cfg.get("config").get("new_arrivals_include_unorganized").truthy()
}

// featureIgnoredTags reads the runtime ignored_tags from curator_config.
// The plugin setting ignoredTags (a comma-separated string in Stash settings)
// is mirrored into curator_config.config_json["ignored_tags"]. The build reads
// it here so an edited ignore list changes the feature version and the model
// fingerprint, and drives the feature-construction exclusion.
func featureIgnoredTags(db dbx) []string {
	cfg, err := sidecarConfig(db)
	if err != nil {
		return nil
	}
	raw := cfg.get("config").get("ignored_tags")
	if raw.kind == jNull {
		return nil
	}
	value := strings.TrimSpace(raw.asString())
	if value == "" {
		return nil
	}
	var ignored []string
	for _, part := range strings.Split(value, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			ignored = append(ignored, name)
		}
	}
	return ignored
}

// featureIgnoredTagIDs maps the ignored tag names to their local tag_ids, so
// the feature-construction pass can drop them by id. Only tags whose exact
// name is in the ignore set are excluded (no bracket heuristics).
func featureIgnoredTagIDs(db dbx, ignoredTags []string) (map[string]bool, error) {
	if len(ignoredTags) == 0 {
		return nil, nil
	}
	names := map[string]bool{}
	for _, name := range ignoredTags {
		names[name] = true
	}
	rows, err := db.Query(`SELECT tag_id, COALESCE(name, '') AS name FROM source_tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var tagID, name string
		if err := rows.Scan(&tagID, &name); err != nil {
			return nil, err
		}
		if names[strings.TrimSpace(name)] {
			ids[tagID] = true
		}
	}
	return ids, rows.Err()
}

// tagWeights is a scene's tag vector before normalization: each tag's base
// weight times its rarity and one-off shrinkage.
func tagWeights(base map[string]float64, documentFrequency map[string]int64, total int) map[string]float64 {
	weighted := make(map[string]float64, len(base))
	for tagID, value := range base {
		frequency := documentFrequency[tagID]
		rarity := math.Min(idfCap, 1+idfStrength*math.Log(float64(total+1)/float64(frequency+1)))
		shrinkage := float64(frequency) / (float64(frequency) + oneOffPrior)
		weighted[tagID] = value * rarity * shrinkage
	}
	return weighted
}

func sceneFeatureRows(sceneID string, baseVectors map[string]map[string]float64,
	documentFrequency map[string]int64, tagMetadata map[string]jVal, total int) []featureRow {
	weighted := tagWeights(baseVectors[sceneID], documentFrequency, total)
	// In name order, so a rebuild from the same data gives the same values.
	tagKeys := sortedStringKeys(weighted)
	var normSquared float64
	for _, tagID := range tagKeys {
		normSquared += weighted[tagID] * weighted[tagID]
	}
	norm := math.Sqrt(normSquared)
	if norm == 0 {
		norm = 1.0
	}
	features := make([]featureRow, 0, len(tagKeys))
	for _, tagID := range tagKeys {
		frequency := documentFrequency[tagID]
		confidence := math.Min(1.0, float64(frequency)/3)
		features = append(features, featureRow{
			entityType: "scene",
			entityID:   sceneID,
			family:     "content",
			name:       "tag:" + tagID,
			value:      weighted[tagID] / norm,
			confidence: confidence,
			metadata:   tagMetadata[tagID],
		})
	}
	return features
}

// sceneTraitRows mirrors FeatureBuilder._trait_features: answered
// performer-describing tags as their own "trait" family. Each is weighted as
// if it were one more tag in the scene's content vector, but stays out of
// that vector, so similarity, neighbours and performer profiles are the same
// as without it; only scoring sees it. Rarity counts scenes per trait.
func sceneTraitRows(sceneIDs []string, baseVectors, traitBase map[string]map[string]float64,
	contentFrequency map[string]int64, tagNames map[string]string, roles map[string]tagRoleResult, total int) []featureRow {
	if len(traitBase) == 0 {
		return nil
	}
	frequency := map[string]int64{}
	for _, values := range traitBase {
		for tagID := range values {
			frequency[tagID]++
		}
	}
	metadata := map[string]jVal{}
	for tagID, count := range frequency {
		metadata[tagID] = jvObj(
			jvKey("tag_id", jvStr(tagID)),
			jvKey("tag_name", jvStr(tagNames[tagID])),
			jvKey("document_frequency", jvInt(count)),
			jvKey("role_reason", jvStr(roles[tagID].reason)),
			jvKey("describes_performer", jvBool(true)),
		)
	}
	var rows []featureRow
	for _, sceneID := range sceneIDs {
		if len(traitBase[sceneID]) == 0 {
			continue
		}
		traitWeights := tagWeights(traitBase[sceneID], frequency, total)
		norm := math.Sqrt(sumSquaresByName(tagWeights(baseVectors[sceneID], contentFrequency, total)) +
			sumSquaresByName(traitWeights))
		for _, tagID := range sortedStringKeys(traitWeights) {
			rows = append(rows, featureRow{
				entityType: "scene",
				entityID:   sceneID,
				family:     "trait",
				name:       "tag:" + tagID,
				value:      traitWeights[tagID] / norm,
				confidence: math.Min(1.0, float64(frequency[tagID])/3),
				metadata:   metadata[tagID],
			})
		}
	}
	return rows
}

func sceneFeatures(db dbx, roles map[string]tagRoleResult, ignoredTagIDs map[string]bool, rec *stageRecorder, progress func(fraction float64)) ([]featureRow, error) {
	answeredTraits, err := answeredTraitTagIDs(db)
	if err != nil {
		return nil, err
	}
	groups, err := readTagGroups(db)
	if err != nil {
		return nil, err
	}
	// An answer on any member of a group lets the whole group's traits in.
	traits := map[string]bool{}
	for tagID := range answeredTraits {
		traits[groups.of(tagID)] = true
	}
	// A member counts by its group's canonical tag, so a group is one kind
	// of tag throughout; an ignored member still stays out.
	counts := func(tagID string) bool {
		canonical := groups.of(tagID)
		return roles[canonical].role == "content" && !ignoredTagIDs[tagID] && !ignoredTagIDs[canonical]
	}
	isTrait := func(tagID string) bool {
		canonical := groups.of(tagID)
		return roles[canonical].role != "content" && traits[canonical] &&
			!ignoredTagIDs[tagID] && !ignoredTagIDs[canonical]
	}
	traitBase := map[string]map[string]float64{}
	addTrait := func(sceneID, tagID string, weight float64) {
		if traitBase[sceneID] == nil {
			traitBase[sceneID] = map[string]float64{}
		}
		if canonical := groups.of(tagID); traitBase[sceneID][canonical] < weight {
			traitBase[sceneID][canonical] = weight
		}
	}
	sceneRows, err := db.Query(`SELECT scene_id FROM source_scene ORDER BY scene_id`)
	if err != nil {
		return nil, err
	}
	var sceneIDs []string
	for sceneRows.Next() {
		var sceneID string
		if err := sceneRows.Scan(&sceneID); err != nil {
			sceneRows.Close()
			return nil, err
		}
		sceneIDs = append(sceneIDs, sceneID)
	}
	sceneRows.Close()
	if err := sceneRows.Err(); err != nil {
		return nil, err
	}
	direct := map[string]map[string]bool{}
	rows, err := db.Query(`SELECT scene_id, tag_id FROM scene_tag WHERE provenance='scene' ORDER BY scene_id, tag_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			rows.Close()
			return nil, err
		}
		if counts(tagID) {
			if direct[sceneID] == nil {
				direct[sceneID] = map[string]bool{}
			}
			direct[sceneID][groups.of(tagID)] = true
		} else if isTrait(tagID) {
			addTrait(sceneID, tagID, 1.0)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	marker := map[string]map[string]bool{}
	rows, err = db.Query(`
SELECT sm.scene_id, sm.primary_tag_id AS tag_id FROM scene_marker sm
WHERE sm.primary_tag_id IS NOT NULL
UNION
SELECT sm.scene_id, mt.tag_id FROM scene_marker sm
JOIN marker_tag mt ON mt.marker_id = sm.marker_id
ORDER BY scene_id, tag_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			rows.Close()
			return nil, err
		}
		if counts(tagID) {
			if marker[sceneID] == nil {
				marker[sceneID] = map[string]bool{}
			}
			marker[sceneID][groups.of(tagID)] = true
		} else if isTrait(tagID) {
			addTrait(sceneID, tagID, markerWeight)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	parents := map[string]map[string]bool{}
	rows, err = db.Query(`SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tagID, parentID string
		if err := rows.Scan(&tagID, &parentID); err != nil {
			rows.Close()
			return nil, err
		}
		// A group's members share their parents; a member under another
		// member is no parent of the group itself.
		tagID, parentID = groups.of(tagID), groups.of(parentID)
		if counts(parentID) && parentID != tagID {
			if parents[tagID] == nil {
				parents[tagID] = map[string]bool{}
			}
			parents[tagID][parentID] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	baseVectors := map[string]map[string]float64{}
	for _, sceneID := range sceneIDs {
		values := map[string]float64{}
		for tagID := range direct[sceneID] {
			values[tagID] = 1.0
			for parent := range parents[tagID] {
				if v := values[parent]; v < parentWeight {
					values[parent] = parentWeight
				}
			}
		}
		for tagID := range marker[sceneID] {
			if v := values[tagID]; v < markerWeight {
				values[tagID] = markerWeight
			}
			for parent := range parents[tagID] {
				combined := markerWeight * parentWeight
				if v := values[parent]; v < combined {
					values[parent] = combined
				}
			}
		}
		baseVectors[sceneID] = values
	}
	documentFrequency := map[string]int64{}
	for _, values := range baseVectors {
		for tagID := range values {
			documentFrequency[tagID]++
		}
	}
	tagNames := map[string]string{}
	rows, err = db.Query(`SELECT tag_id, COALESCE(name, '') AS name FROM source_tag`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tagID, name string
		if err := rows.Scan(&tagID, &name); err != nil {
			rows.Close()
			return nil, err
		}
		tagNames[tagID] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	total := maxInt(1, len(sceneIDs))
	// A tag's metadata is the same in every scene, and publish keeps only the
	// first copy per feature, so every row shares one object per tag instead of
	// allocating its own (one per scene-tag row dominated the build's heap).
	tagMetadata := make(map[string]jVal, len(documentFrequency))
	for tagID, frequency := range documentFrequency {
		tagMetadata[tagID] = jvObj(
			jvKey("tag_id", jvStr(tagID)),
			jvKey("tag_name", jvStr(tagNames[tagID])),
			jvKey("document_frequency", jvInt(frequency)),
			jvKey("role_reason", jvStr(roles[tagID].reason)),
		)
	}
	// Each scene's content rows depend only on its own vector and the
	// precomputed frequency maps, so the pass is row-independent: run it in
	// fixed chunks (the kernel pattern) with progress ticks emitted in scene
	// order.
	var features []featureRow
	sceneCount := len(sceneIDs)
	progressReporter := newOrderedProgress()
	reporterDone := make(chan struct{})
	go func() {
		defer close(reporterDone)
		progressReporter.wait(reportPoints(sceneCount), func(completed int) {
			if progress != nil {
				progress(0.10 + 0.30*float64(completed)/float64(maxInt(1, sceneCount)))
			}
		})
	}()
	features = parallelChunks(sceneCount, nthreads(0), func(start, end int) []featureRow {
		var out []featureRow
		for _, sceneID := range sceneIDs[start:end] {
			out = append(out, sceneFeatureRows(sceneID, baseVectors, documentFrequency,
				tagMetadata, total)...)
			progressReporter.done()
		}
		return out
	})
	<-reporterDone
	features = append(features, sceneTraitRows(sceneIDs, baseVectors, traitBase, documentFrequency,
		tagNames, roles, total)...)
	rows, err = db.Query(`SELECT scene_id, performer_id FROM scene_performer ORDER BY scene_id, performer_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID, performerID string
		if err := rows.Scan(&sceneID, &performerID); err != nil {
			rows.Close()
			return nil, err
		}
		features = append(features, featureRow{
			entityType: "scene",
			entityID:   sceneID,
			family:     "performer_identity",
			name:       "performer:" + performerID,
			value:      1.0,
			confidence: 1.0,
			metadata:   jvObj(jvKey("performer_id", jvStr(performerID))),
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(`SELECT scene_id, studio_id FROM source_scene WHERE studio_id IS NOT NULL ORDER BY scene_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID, studioID string
		if err := rows.Scan(&sceneID, &studioID); err != nil {
			rows.Close()
			return nil, err
		}
		features = append(features, featureRow{
			entityType: "scene",
			entityID:   sceneID,
			family:     "studio",
			name:       "studio:" + studioID,
			value:      1.0,
			confidence: 1.0,
			metadata:   jvObj(jvKey("studio_id", jvStr(studioID))),
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(`SELECT scene_id, count(*) AS performer_count FROM scene_performer GROUP BY scene_id HAVING count(*) > 1 ORDER BY scene_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID string
		var performerCount int64
		if err := rows.Scan(&sceneID, &performerCount); err != nil {
			rows.Close()
			return nil, err
		}
		features = append(features, featureRow{
			entityType: "scene",
			entityID:   sceneID,
			family:     "structure",
			name:       "multiple_performers",
			value:      math.Min(1.0, float64(performerCount-1)/3),
			confidence: 1.0,
			metadata:   jvObj(jvKey("performer_count", jvInt(performerCount))),
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return features, nil
}

// performerFeatures mirrors FeatureBuilder._performer_features.
func performerFeatures(db dbx, sceneFeatures []featureRow, progress func(fraction float64)) ([]featureRow, error) {
	contentByScene := map[string][]featureRow{}
	for _, feature := range sceneFeatures {
		if feature.entityType == "scene" && feature.family == "content" {
			contentByScene[feature.entityID] = append(contentByScene[feature.entityID], feature)
		}
	}
	scenesByPerformer := map[string][]string{}
	rows, err := db.Query(`SELECT performer_id, scene_id FROM scene_performer ORDER BY performer_id, scene_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var performerID, sceneID string
		if err := rows.Scan(&performerID, &sceneID); err != nil {
			rows.Close()
			return nil, err
		}
		scenesByPerformer[performerID] = append(scenesByPerformer[performerID], sceneID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var features []featureRow
	for _, performerID := range sortedStringKeys(scenesByPerformer) {
		sceneIDs := scenesByPerformer[performerID]
		aggregate := map[string]float64{}
		for _, sceneID := range sceneIDs {
			for _, feature := range contentByScene[sceneID] {
				aggregate[feature.name] += feature.value
			}
		}
		names := sortedStringKeys(aggregate)
		var normSquared float64
		for _, name := range names {
			normSquared += aggregate[name] * aggregate[name]
		}
		norm := math.Sqrt(normSquared)
		if norm == 0 {
			norm = 1.0
		}
		for _, name := range names {
			features = append(features, featureRow{
				entityType: "performer",
				entityID:   performerID,
				family:     "profile:content",
				name:       name,
				value:      aggregate[name] / norm,
				confidence: math.Min(1.0, float64(len(sceneIDs))/5),
				metadata:   jvObj(jvKey("scene_count", jvInt(int64(len(sceneIDs))))),
			})
		}
	}
	ages := map[string][]float64{}
	rows, err = db.Query(`
SELECT sp.performer_id, p.birthdate, s.scene_date
FROM scene_performer sp JOIN source_performer p ON p.performer_id=sp.performer_id
JOIN source_scene s ON s.scene_id=sp.scene_id
WHERE p.birthdate IS NOT NULL AND s.scene_date IS NOT NULL
ORDER BY sp.performer_id, s.scene_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var performerID, birthdate, sceneDate string
		if err := rows.Scan(&performerID, &birthdate, &sceneDate); err != nil {
			rows.Close()
			return nil, err
		}
		born, errBorn := time.Parse("2006-01-02", birthdate)
		recorded, errRecorded := time.Parse("2006-01-02", sceneDate)
		if errBorn != nil || errRecorded != nil {
			continue
		}
		age := float64(recorded.Unix()-born.Unix()) / 86_400 / 365.2425
		if age >= 18 && age <= 100 {
			ages[performerID] = append(ages[performerID], age)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	fallbackAugmented := map[string]bool{}
	rows, err = db.Query(`
SELECT sp.performer_id, count(DISTINCT sp.scene_id) AS support
FROM scene_performer sp JOIN scene_tag st ON st.scene_id=sp.scene_id
JOIN source_tag t ON t.tag_id=st.tag_id
WHERE lower(t.name) LIKE '%augmentation%' OR lower(t.name) LIKE '%fake tits%'
GROUP BY sp.performer_id HAVING count(DISTINCT sp.scene_id) >= 2`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var performerID string
		var support int64
		if err := rows.Scan(&performerID, &support); err != nil {
			rows.Close()
			return nil, err
		}
		fallbackAugmented[performerID] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	type performerRow struct {
		performerID  string
		ethnicity    string
		eyeColor     string
		hairColor    string
		heightCM     *float64
		weightKG     *float64
		measurements string
		augmentation string
		tattoos      string
		piercings    string
	}
	var performerRows []performerRow
	rows, err = db.Query(`
SELECT performer_id, ethnicity, country, eye_color, hair_color, height_cm,
       weight_kg, measurements, augmentation, tattoos, piercings
FROM source_performer ORDER BY performer_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var performerID string
		var ethnicity, country, eyeColor, hairColor, measurements, augmentation, tattoos, piercings sql.NullString
		var heightCM, weightKG sql.NullFloat64
		if err := rows.Scan(&performerID, &ethnicity, &country, &eyeColor, &hairColor,
			&heightCM, &weightKG, &measurements, &augmentation, &tattoos, &piercings); err != nil {
			rows.Close()
			return nil, err
		}
		row := performerRow{
			performerID:  performerID,
			ethnicity:    ethnicity.String,
			eyeColor:     eyeColor.String,
			hairColor:    hairColor.String,
			measurements: measurements.String,
			augmentation: augmentation.String,
			tattoos:      tattoos.String,
			piercings:    piercings.String,
		}
		if heightCM.Valid {
			row.heightCM = &heightCM.Float64
		}
		if weightKG.Valid {
			row.weightKG = &weightKG.Float64
		}
		performerRows = append(performerRows, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for position, row := range performerRows {
		performerID := row.performerID
		measurements := parseMeasurements(row.measurements)
		numeric := []struct {
			name       string
			value      float64
			confidence float64
		}{}
		if row.weightKG != nil {
			numeric = append(numeric, struct {
				name       string
				value      float64
				confidence float64
			}{"weight_kg", *row.weightKG, 1.0})
		}
		if measurements != nil {
			numeric = append(numeric,
				struct {
					name       string
					value      float64
					confidence float64
				}{"band_inches", measurements.bandInches, measurements.confidence},
				struct {
					name       string
					value      float64
					confidence float64
				}{"waist_inches", measurements.waistInches, measurements.confidence},
				struct {
					name       string
					value      float64
					confidence float64
				}{"hip_inches", measurements.hipInches, measurements.confidence},
				struct {
					name       string
					value      float64
					confidence float64
				}{"waist_to_hip", measurements.waistToHip, measurements.confidence},
			)
			if measurements.hasCup {
				numeric = append(numeric, struct {
					name       string
					value      float64
					confidence float64
				}{"cup_index", measurements.cupIndex, measurements.confidence})
			}
		}
		sort.SliceStable(numeric, func(i, j int) bool { return numeric[i].name < numeric[j].name })
		for _, item := range numeric {
			features = append(features, featureRow{
				entityType: "performer",
				entityID:   performerID,
				family:     "profile:measurements",
				name:       item.name,
				value:      item.value,
				confidence: item.confidence,
				metadata:   jvObj(),
			})
		}
		if row.heightCM != nil {
			features = append(features, featureRow{
				entityType: "performer",
				entityID:   performerID,
				family:     "profile:height",
				name:       "height_cm",
				value:      *row.heightCM,
				confidence: 1.0,
				metadata:   jvObj(),
			})
		}
		if samples := ages[performerID]; len(samples) > 0 {
			var sum float64
			for _, sample := range samples {
				sum += sample
			}
			features = append(features, featureRow{
				entityType: "performer",
				entityID:   performerID,
				family:     "profile:age",
				name:       "age_recording",
				value:      sum / float64(len(samples)),
				confidence: math.Min(1.0, float64(len(samples))/3),
				metadata:   jvObj(jvKey("sample_size", jvInt(int64(len(samples))))),
			})
		}
		for _, category := range []struct {
			block, prefix, raw string
			confidence         float64
		}{
			{"hair", "hair", row.hairColor, 0.65},
			{"ethnicity", "ethnicity", row.ethnicity, 0.9},
			{"eyes", "eye", row.eyeColor, 0.9},
		} {
			raw := strings.TrimSpace(category.raw)
			if raw != "" {
				features = append(features, featureRow{
					entityType: "performer",
					entityID:   performerID,
					family:     "profile:" + category.block,
					name:       category.prefix + ":" + strings.ToLower(raw),
					value:      1.0,
					confidence: category.confidence,
					metadata:   jvObj(jvKey("display", jvStr(raw))),
				})
			}
		}
		for _, block := range []struct{ block, raw string }{
			{"tattoos", row.tattoos},
			{"piercings", row.piercings},
		} {
			if block.raw == "" {
				continue
			}
			category := presenceCategory(block.raw)
			if category != "" {
				features = append(features, featureRow{
					entityType: "performer",
					entityID:   performerID,
					family:     "profile:" + block.block,
					name:       category,
					value:      1.0,
					confidence: 0.8,
					metadata:   jvObj(),
				})
			}
		}
		augmentation, _ := augmentationCategory(jvStr(row.augmentation))
		confidence := 1.0
		provenance := "performer_metadata"
		if augmentation == "" && fallbackAugmented[performerID] {
			augmentation = "augmented"
			confidence = 0.55
			provenance = "repeated_scene_tags"
		}
		if augmentation != "" {
			features = append(features, featureRow{
				entityType: "performer",
				entityID:   performerID,
				family:     "profile:augmentation",
				name:       augmentation,
				value:      1.0,
				confidence: confidence,
				metadata:   jvObj(jvKey("provenance", jvStr(provenance))),
			})
		}
		if progress != nil && (position+1 == len(performerRows) || (position+1)%250 == 0) {
			progress(0.45 + 0.15*float64(position+1)/float64(maxInt(1, len(performerRows))))
		}
	}
	return features, nil
}

func sortedStringKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// featureID mirrors FeatureBuilder._feature_id.
func featureID(featureVersion, entityType, family, name string) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s", entityType, family, name)))
	return fmt.Sprintf("%s-%s", featureVersion, hex.EncodeToString(digest[:])[:24])
}

// featureBuild runs the FeatureBuilder pipeline and returns the feature
// version plus whether the published feature was reused, recording the
// feature_* stage timings, spans, and per-stage memory into rec (mirroring
// FeatureBuilder.build's lookup/build/publish/total keys).
// featureBuild builds (or reuses) the feature artifact, then refreshes the
// taste map islands and the performer map, which follow the same library
// data. Each is rebuilt only when its input changed, and a failure there
// never blocks the build.
//
// The features of a new build come along in memory; the caller must call their
// finish. They are nil when an earlier build is reused.
func featureBuild(db dbx, nowMs int64, ignoredTags []string, rec *stageRecorder, progress func(fraction float64)) (string, *builtFeatures, error) {
	version, built, err := featureBuildArtifacts(db, nowMs, ignoredTags, rec, progress)
	if err != nil || !buildMaps {
		return version, built, err
	}
	// Both maps read the same library input; load it once.
	var in *islandInput
	if err := rec.stage("", "model.taste_islands", func() error {
		var err error
		if in, err = loadIslandInput(db); err != nil || in == nil {
			return err
		}
		_, err = refreshTasteIslandsFrom(db, in, nowMs)
		return err
	}); err != nil {
		fmt.Fprintf(os.Stderr, "taste islands skipped: %v\n", err)
	}
	if in != nil {
		if err := rec.stage("", "model.performer_map", func() error {
			_, err := refreshPerformerMap(db, in, nowMs)
			return err
		}); err != nil {
			fmt.Fprintf(os.Stderr, "performer map skipped: %v\n", err)
		}
	}
	return version, built, nil
}

func featureBuildArtifacts(db dbx, nowMs int64, ignoredTags []string, rec *stageRecorder, progress func(fraction float64)) (string, *builtFeatures, error) {
	started := time.Now()
	sourceFingerprint, err := featureSourceFingerprint(db)
	if err != nil {
		return "", nil, err
	}
	if progress != nil {
		progress(0.05)
	}
	effectiveConfig := featureConfigCanonicalJSONWith(ignoredTags)
	versionHash := sha256.Sum256([]byte(sourceFingerprint + "\x00" + effectiveConfig))
	featureVersion := fmt.Sprintf("fv-%s", hex.EncodeToString(versionHash[:])[:20])
	var status string
	var validationStatus sql.NullString
	var basename sql.NullString
	err = db.QueryRow(`SELECT status, artifact_basename, validation_status FROM feature_build WHERE feature_version = ?`,
		featureVersion).Scan(&status, &basename, &validationStatus)
	if err == nil && status == "published" && validationStatus.Valid && validationStatus.String == "valid" && basename.Valid {
		corePath, pathErr := coreDatabasePath(db)
		if pathErr == nil {
			path, pathErr := artifactPath(corePath, basename.String)
			if pathErr == nil {
				if _, statErr := os.Stat(path); statErr == nil {
					if err := withTxn(db, func(conn *sql.Conn) error {
						_, err := conn.ExecContext(context.Background(),
							`UPDATE feature_build SET reuse_count=reuse_count+1 WHERE feature_version=?`,
							featureVersion)
						return err
					}); err != nil {
						return "", nil, err
					}
					if progress != nil {
						progress(1.0)
					}
					rec.set("feature_lookup", elapsedMs(started))
					rec.set("feature_total", elapsedMs(started))
					return featureVersion, nil, nil
				}
			}
		}
	} else if err != nil && err != sql.ErrNoRows {
		return "", nil, err
	}
	rec.set("feature_lookup", elapsedMs(started))
	insertErr := withTxn(db, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `
INSERT INTO feature_build(
    feature_version, status, config_json, source_fingerprint, created_at_ms
) VALUES (?, 'building', ?, ?, ?)
ON CONFLICT(feature_version) DO UPDATE SET status='building', error=NULL`,
			featureVersion, effectiveConfig, sourceFingerprint, nowMs)
		return err
	})
	if insertErr != nil {
		return "", nil, insertErr
	}
	var roles map[string]tagRoleResult
	var sceneRows []featureRow
	var performerRows []featureRow
	err = rec.stage("feature_build", "", func() error {
		if err := rec.stage("", "feature.roles", func() error {
			var err error
			roles, err = resolveTagRoles(db, ignoredTags)
			return err
		}); err != nil {
			return err
		}
		if progress != nil {
			progress(0.10)
		}
		ignoredTagIDs, err := featureIgnoredTagIDs(db, ignoredTags)
		if err != nil {
			return err
		}
		if err := rec.stage("", "feature.scene_features", func() error {
			var err error
			sceneRows, err = sceneFeatures(db, roles, ignoredTagIDs, rec, progress)
			return err
		}); err != nil {
			return err
		}
		if progress != nil {
			progress(0.45)
		}
		if err := rec.stage("", "feature.performer_features", func() error {
			var err error
			performerRows, err = performerFeatures(db, sceneRows, progress)
			return err
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	if progress != nil {
		progress(0.60)
	}
	allFeatures := make([]featureRow, 0, len(sceneRows)+len(performerRows))
	allFeatures = append(append(allFeatures, sceneRows...), performerRows...)
	sceneRows, performerRows = nil, nil
	built, err := featurePublish(db, featureVersion, sourceFingerprint, roles, allFeatures, nowMs, rec)
	failed := func(err error) error {
		if failErr := withTxn(db, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(context.Background(),
				`UPDATE feature_build SET status='failed', error=? WHERE feature_version=?`,
				truncateString(err.Error(), 2000), featureVersion)
			return err
		}); failErr != nil {
			return failErr
		}
		return err
	}
	if err != nil {
		return "", nil, failed(err)
	}
	publish := built.finish
	built.finish = func() error {
		if err := publish(); err != nil {
			return failed(err)
		}
		rec.set("feature_total", elapsedMs(started))
		return nil
	}
	if progress != nil {
		progress(1.0)
	}
	return featureVersion, built, nil
}

// featurePublish mirrors FeatureBuilder._publish, recording the publish
// stages (feature_database_writing / feature_indexing / feature_validation /
// feature_publication) into rec.
func featurePublish(db dbx, featureVersion, sourceFingerprint string, roles map[string]tagRoleResult,
	features []featureRow, nowMs int64, rec *stageRecorder) (*builtFeatures, error) {
	configVersion := "cfg-" + featureFingerprint()[:20]
	type definition struct {
		featureID string
		metadata  jVal
	}
	type definitionKey struct{ entityType, family, name string }
	definitions := map[definitionKey]definition{}
	sceneIDs := map[string]bool{}
	performerIDs := map[string]bool{}
	for i := range features {
		feature := &features[i]
		key := definitionKey{feature.entityType, feature.family, feature.name}
		known, ok := definitions[key]
		if !ok {
			known = definition{
				featureID: featureID(featureVersion, feature.entityType, feature.family, feature.name),
				metadata:  feature.metadata,
			}
			definitions[key] = known
		}
		feature.featureID = known.featureID
		if feature.entityType == "scene" {
			sceneIDs[feature.entityID] = true
		} else {
			performerIDs[feature.entityID] = true
		}
	}
	sort.SliceStable(features, func(i, j int) bool {
		a, b := &features[i], &features[j]
		if a.entityType != b.entityType {
			return a.entityType < b.entityType
		}
		if a.entityID != b.entityID {
			return a.entityID < b.entityID
		}
		if a.family != b.family {
			return a.family < b.family
		}
		return a.name < b.name
	})
	built := newBuiltFeatures(features)
	// The rows are written from what the scoring uses, so the scenes' rows
	// needn't be held twice. Performers sort before scenes.
	scenes := built.scenes
	performers := slices.Clone(features[:sort.Search(len(features), func(i int) bool { return features[i].entityType != "performer" })])
	features = nil
	sceneCount := int64(len(sceneIDs))
	performerCount := int64(len(performerIDs))
	corePath, err := coreDatabasePath(db)
	if err != nil {
		return nil, err
	}
	var artifact dbx
	var temporary, final string
	published := false
	fail := func(err error) error {
		if !published {
			discardArtifact(artifact, temporary)
			if _, statErr := os.Stat(temporary); os.IsNotExist(statErr) {
				os.Remove(final)
			}
		}
		return err
	}
	// What the sidecar itself holds comes first; the file is then written beside
	// the scoring, and touches nothing but itself until finish.
	if err := withTxn(db, func(conn *sql.Conn) error {
		ctx := context.Background()
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM tag_role WHERE config_version = ?`, configVersion); err != nil {
			return err
		}
		sortedRoleIDs := make([]string, 0, len(roles))
		for tagID := range roles {
			sortedRoleIDs = append(sortedRoleIDs, tagID)
		}
		sort.Strings(sortedRoleIDs)
		for _, tagID := range sortedRoleIDs {
			result := roles[tagID]
			if _, err := conn.ExecContext(ctx, `
INSERT INTO tag_role(tag_id, config_version, role, resolution_reason)
VALUES (?, ?, ?, ?)`, tagID, configVersion, result.role, result.reason); err != nil {
				return err
			}
		}
		for _, tagID := range sortedRoleIDs {
			taxonomy := roles[tagID].taxonomy
			if taxonomy.snapshotID == "" {
				continue
			}
			externalTagID := any(nil)
			if taxonomy.externalTagID != "" {
				externalTagID = taxonomy.externalTagID
			}
			externalCategoryID := any(nil)
			if taxonomy.externalCategoryID != "" {
				externalCategoryID = taxonomy.externalCategoryID
			}
			if _, err := conn.ExecContext(ctx, `
INSERT INTO tag_taxonomy_match(
    local_tag_id, snapshot_id, external_tag_id, external_category_id,
    match_method, confidence, ambiguity_count
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(local_tag_id, snapshot_id) DO UPDATE SET
    external_tag_id=excluded.external_tag_id,
    external_category_id=excluded.external_category_id,
    match_method=excluded.match_method,
    confidence=excluded.confidence,
    ambiguity_count=excluded.ambiguity_count`,
				tagID, taxonomy.snapshotID, externalTagID, externalCategoryID,
				taxonomy.method, taxonomy.confidence, taxonomy.ambiguityCount); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	var summary jVal
	written := make(chan error, 1)
	write := func() error {
		// database_writing: create_artifact + the artifact definition/entity_feature writes (Python's writing_started
		// boundary, before create_artifact).
		err = rec.stage("feature_database_writing", "feature.publish_write", func() error {
			var err error
			artifact, temporary, final, err = createArtifact(corePath, "feature", featureVersion)
			if err != nil {
				return err
			}
			return withTxn(artifact, func(conn *sql.Conn) error {
				definitionKeys := make([]definitionKey, 0, len(definitions))
				for key := range definitions {
					definitionKeys = append(definitionKeys, key)
				}
				sort.Slice(definitionKeys, func(i, j int) bool {
					a, b := definitionKeys[i], definitionKeys[j]
					if a.entityType != b.entityType {
						return a.entityType < b.entityType
					}
					if a.family != b.family {
						return a.family < b.family
					}
					return a.name < b.name
				})
				definitionRows := make([][]any, 0, len(definitionKeys))
				for _, key := range definitionKeys {
					definition := definitions[key]
					definitionRows = append(definitionRows, []any{
						definition.featureID, featureVersion, key.family, key.name,
						definition.metadata.marshalSortedKeys(),
					})
				}
				if err := execMultiRow(conn, `
INSERT INTO feature_definition(
    feature_id, feature_version, family, name, provenance, metadata_json
) VALUES (?, ?, ?, ?, 'feature_builder', ?)`, definitionRows); err != nil {
					return err
				}
				// Stream the row arrays in bounded chunks instead of materializing
				// every row as []any up front: the build holds ~1.7M feature rows
				// at production scale, and three full [][]any copies (featureRows,
				// searchRows, plus the sortedFeatures copy removed above) stacked
				// the feature_database_writing peak to ~2 GB. Chunking keeps the
				// same per-statement batching and the exact same row order, so the
				// differential gate (SELECT * per table, rowid order) is unchanged.
				const publishRowChunk = 4000
				featureRows := make([][]any, 0, publishRowChunk)
				flushFeatureRows := func() error {
					if len(featureRows) == 0 {
						return nil
					}
					if err := execMultiRow(conn, `
INSERT INTO entity_feature(
    feature_version, entity_type, entity_id, feature_id, value, confidence
) VALUES (?, ?, ?, ?, ?, ?)`, featureRows); err != nil {
						return err
					}
					featureRows = featureRows[:0]
					return nil
				}
				searchRows := make([][]any, 0, publishRowChunk)
				flushSearchRows := func() error {
					if len(searchRows) == 0 {
						return nil
					}
					if err := execMultiRow(conn, `
INSERT INTO scene_content_search(
    feature_version, feature_id, scene_id, value
) VALUES (?, ?, ?, ?)`, searchRows); err != nil {
						return err
					}
					searchRows = searchRows[:0]
					return nil
				}
				add := func(entityType, entityID, featureID string, value, confidence float64, search bool) error {
					featureRows = append(featureRows, []any{featureVersion, entityType, entityID, featureID, value, confidence})
					if len(featureRows) >= publishRowChunk {
						if err := flushFeatureRows(); err != nil {
							return err
						}
					}
					if search {
						searchRows = append(searchRows, []any{featureVersion, featureID, entityID, value})
						if len(searchRows) >= publishRowChunk {
							return flushSearchRows()
						}
					}
					return nil
				}
				for _, feature := range performers {
					if err := add("performer", feature.entityID, feature.featureID, feature.value, feature.confidence, false); err != nil {
						return err
					}
				}
				for _, sceneID := range sortedStringKeys(scenes) {
					for _, feature := range scenes[sceneID] {
						if err := add("scene", sceneID, feature.featureID, feature.value, feature.confidence, feature.family == "content"); err != nil {
							return err
						}
					}
				}
				if err := flushFeatureRows(); err != nil {
					return err
				}
				if err := flushSearchRows(); err != nil {
					return err
				}
				profileRows := make([][]any, 0, publishRowChunk)
				for _, profile := range performerProfileJSON(performers) {
					profileRows = append(profileRows, []any{featureVersion, profile[0], profile[1]})
					if len(profileRows) >= publishRowChunk {
						if err := execMultiRow(conn, `
INSERT INTO performer_profile(feature_version, performer_id, profile_json) VALUES (?, ?, ?)`, profileRows); err != nil {
							return err
						}
						profileRows = profileRows[:0]
					}
				}
				if len(profileRows) > 0 {
					return execMultiRow(conn, `
INSERT INTO performer_profile(feature_version, performer_id, profile_json) VALUES (?, ?, ?)`, profileRows)
				}
				return nil
			})
		})
		if err != nil {
			return fail(err)
		}
		if err := rec.stage("feature_indexing", "feature.publish_index", func() error {
			return artifactCreateIndexes(artifact, "feature")
		}); err != nil {
			return fail(err)
		}
		if err := rec.stage("feature_validation", "", func() error {
			var storedScene, storedPerformer, storedFeatures int64
			err := artifact.QueryRow(`
SELECT
    (SELECT count(DISTINCT entity_id) FROM entity_feature
     WHERE feature_version=? AND entity_type='scene'),
    (SELECT count(DISTINCT entity_id) FROM entity_feature
     WHERE feature_version=? AND entity_type='performer'),
    (SELECT count(*) FROM feature_definition WHERE feature_version=?)`,
				featureVersion, featureVersion, featureVersion).Scan(&storedScene, &storedPerformer, &storedFeatures)
			if err != nil {
				return err
			}
			if storedScene != sceneCount || storedPerformer != performerCount || storedFeatures != int64(len(definitions)) {
				return fmt.Errorf("feature validation failed: expected (%d, %d, %d), stored (%d, %d, %d)",
					sceneCount, performerCount, len(definitions), storedScene, storedPerformer, storedFeatures)
			}
			var vErr error
			summary, vErr = artifactValidate(artifact, "feature", map[string]int64{
				"scenes": sceneCount, "performers": performerCount, "features": int64(len(definitions)),
			}, true)
			return vErr
		}); err != nil {
			return fail(err)
		}
		return nil
	}
	go func() { written <- write() }()
	built.finish = func() error {
		if err := <-written; err != nil {
			return err
		}
		if err := rec.stage("feature_publication", "", func() error {
			size, err := publishArtifactFile(artifact, temporary, final)
			if err != nil {
				return err
			}
			artifact = nil
			if err := withTxn(db, func(conn *sql.Conn) error {
				ctx := context.Background()
				if _, err := conn.ExecContext(ctx,
					`UPDATE feature_build SET status='superseded' WHERE status='published'`); err != nil {
					return err
				}
				_, err := conn.ExecContext(ctx, `
UPDATE feature_build SET status='published', source_fingerprint=?,
    published_at_ms=?, error=NULL, scene_count=?, performer_count=?,
    feature_count=?, artifact_basename=?, artifact_schema_version=?,
    artifact_bytes=?, validation_status='valid',
    validation_summary_json=?, cleanup_error=NULL
WHERE feature_version=?`,
					sourceFingerprint, nowMs, sceneCount, performerCount, int64(len(definitions)),
					filepath.Base(final), artifactSchemaVersion, size,
					summary.marshalSortedKeys(), featureVersion)
				return err
			}); err != nil {
				return err
			}
			published = true
			return activateArtifact(db, "feature", final)
		}); err != nil {
			return err
		}
		return nil
	}
	return built, nil
}
