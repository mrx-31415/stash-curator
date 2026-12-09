package main

// Tag groups: tags the user told Curator to treat as one, such as a general
// tag and its "(Female)" variant, or two spellings of the same thing. Scenes
// carrying any member count once for the group's first member (the
// canonical tag): one feature, one watch lift over the union of scenes, the
// members' answers combined, one entry on the taste page. Stash's own tags
// are never changed.
//
// The state is a small JSON value in application_meta, mirrored by
// curator/features/tag_groups.py:
//
//	{"groups": [["canonical", "member", ...], ...], "not_same": [["a", "b"], ...]}
//
// not_same holds suggested pairs the user said are different; each pair is
// sorted.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const tagGroupsMetaKey = "tag_groups"

type tagGroupState struct {
	Groups  [][]string  `json:"groups"`
	NotSame [][2]string `json:"not_same"`
}

type tagGroups struct {
	state tagGroupState
	canon map[string]string
}

func readTagGroups(db dbx) (tagGroups, error) {
	groups := tagGroups{canon: map[string]string{}}
	var raw string
	err := db.QueryRow(`SELECT value FROM application_meta WHERE key=?`, tagGroupsMetaKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return groups, nil
	}
	if err != nil {
		return groups, err
	}
	var state tagGroupState
	if json.Unmarshal([]byte(raw), &state) != nil {
		return groups, nil
	}
	groups.state = normalizeTagGroupState(state)
	for _, group := range groups.state.Groups {
		for _, member := range group[1:] {
			groups.canon[member] = group[0]
		}
	}
	return groups, nil
}

// normalizeTagGroupState drops groups with fewer than two distinct members
// and lets a tag belong to one group only (its first).
func normalizeTagGroupState(state tagGroupState) tagGroupState {
	seen := map[string]bool{}
	out := tagGroupState{Groups: [][]string{}, NotSame: [][2]string{}}
	for _, group := range state.Groups {
		var members []string
		for _, tagID := range group {
			if tagID != "" && !seen[tagID] {
				seen[tagID] = true
				members = append(members, tagID)
			}
		}
		if len(members) >= 2 {
			out.Groups = append(out.Groups, members)
		}
	}
	pairs := map[[2]string]bool{}
	for _, pair := range state.NotSame {
		a, b := pair[0], pair[1]
		if a == "" || b == "" || a == b {
			continue
		}
		if b < a {
			a, b = b, a
		}
		if !pairs[[2]string{a, b}] {
			pairs[[2]string{a, b}] = true
			out.NotSame = append(out.NotSame, [2]string{a, b})
		}
	}
	return out
}

// of returns the tag a tag counts as: its group's canonical tag, or itself.
func (g tagGroups) of(tagID string) string {
	if canonical, ok := g.canon[tagID]; ok {
		return canonical
	}
	return tagID
}

// members returns every tag that counts as canonical, canonical first.
func (g tagGroups) members(canonical string) []string {
	for _, group := range g.state.Groups {
		if group[0] == canonical {
			return group
		}
	}
	return []string{canonical}
}

// fingerprint is the part of the feature source fingerprint that groups
// decide; empty without groups so libraries without any keep their cache.
func (g tagGroups) fingerprint() string {
	if len(g.state.Groups) == 0 {
		return ""
	}
	parts := make([]string, 0, len(g.state.Groups))
	for _, group := range g.state.Groups {
		members := append([]string(nil), group[1:]...)
		sort.Strings(members)
		parts = append(parts, group[0]+"="+strings.Join(members, ","))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

// Suggestions: pairs of tags that may name one thing. A pair is suggested
// for any of these reasons:
//   - overlap: most scenes with either carry both (Jaccard). Acts that merely
//     go together (Cowgirl and Missionary) stay below the bar on a real
//     library.
//   - name: the names say the same once folded ("Blond Hair" and "Blonde
//     Hair (Female)", "Goth" and "Goth Girl"). No overlap is needed: two
//     names for one thing often come from different taggers and never meet
//     on a scene.
//   - stashdb: both tags resolve to the same StashDB tag (one is an alias).
//   - nested: one name adds words to the other and its scenes nearly all
//     carry the other too, among tags that are not broad.
const (
	tagGroupMinScenes       = 20
	tagGroupPairMinScenes   = 8
	tagGroupNameMinScenes   = 3
	tagGroupOverlap         = 0.75
	tagGroupNestedOverlap   = 0.3
	tagGroupNestedContained = 0.9
	tagGroupNestedMaxShare  = 0.05
	tagGroupSuggestLimit    = 100
)

const (
	tagGroupReasonOverlap = 1 << iota
	tagGroupReasonName
	tagGroupReasonStashDB
	tagGroupReasonNested
)

// Only a female qualifier is dropped: most tags describe the woman, so
// "Goth Girl" is "Goth". A male one, "(BGG)" or "(2 Targets)" narrows a tag.
var tagGroupFemale = regexp.MustCompile(`(?i)\(\s*female\s*\)`)
var tagGroupNonWord = regexp.MustCompile(`[^a-z0-9]+`)

var tagGroupFemaleWords = map[string]bool{"woman": true, "women": true, "girl": true, "female": true, "her": true}

var tagGroupSynonyms = map[string]string{
	"blonde": "blond", "boob": "tit", "breast": "tit", "titty": "tit", "titties": "tit",
	"butt": "ass", "booty": "ass", "vagina": "pussy", "semen": "cum", "nylon": "stocking",
}

// Words that only come plural: "Shorts" is not "Short".
var tagGroupPluralOnly = map[string]bool{
	"shorts": true, "pants": true, "glasses": true, "tights": true, "jeans": true,
	"panties": true, "leggings": true, "pantyhose": true, "overalls": true, "sweatpants": true,
}

// tagGroupNameWords folds a tag name to the words that say what it is: no
// female qualifier, punctuation or plural s, common synonyms as one word.
func tagGroupNameWords(name string) []string {
	folded := strings.ToLower(tagGroupFemale.ReplaceAllString(name, " "))
	var words []string
	for _, word := range tagGroupNonWord.Split(folded, -1) {
		if word == "" {
			continue
		}
		if !tagGroupPluralOnly[word] && len(word) > 3 && strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss") {
			word = strings.TrimSuffix(word, "s")
		}
		if synonym, ok := tagGroupSynonyms[word]; ok {
			word = synonym
		}
		if tagGroupFemaleWords[word] {
			continue
		}
		words = append(words, word)
	}
	return words
}

// tagGroupNameKey is the folded name, word order kept ("Older Man / Younger
// Woman" is not "Older Woman / Younger Man").
func tagGroupNameKey(name string) string {
	return strings.Join(tagGroupNameWords(name), "")
}

// tagGroupNested reports whether one name is the other plus extra words.
func tagGroupNested(a, b string) bool {
	wa, wb := tagGroupNameWords(a), tagGroupNameWords(b)
	if len(wa) == 0 || len(wb) == 0 || len(wa) == len(wb) {
		return false
	}
	if len(wa) > len(wb) {
		wa, wb = wb, wa
	}
	have := map[string]bool{}
	for _, word := range wb {
		have[word] = true
	}
	for _, word := range wa {
		if !have[word] {
			return false
		}
	}
	return true
}

type tagGroupTag struct {
	id, name string
	scenes   int
}

func (t tagGroupTag) json() jVal {
	return jvObj(jvKey("tag_id", jvStr(t.id)), jvKey("name", jvStr(t.name)), jvKey("scenes", jvInt(int64(t.scenes))))
}

// tagGroupLibrary reads the tags that can be grouped (content and
// performer-describing tags) with the scenes tagged with each directly.
func tagGroupLibrary(db dbx) (map[string]tagGroupTag, map[string][]string, error) {
	configVersion, err := effectiveTagRoleConfigVersion(db)
	if err != nil {
		return nil, nil, err
	}
	tags := map[string]tagGroupTag{}
	rows, err := db.Query(`SELECT t.tag_id, COALESCE(t.name, '') FROM source_tag t
JOIN tag_role r ON r.tag_id=t.tag_id AND r.config_version=?
WHERE r.role IN ('content', 'performer_attribute')`, configVersion)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var tag tagGroupTag
		if err := rows.Scan(&tag.id, &tag.name); err != nil {
			rows.Close()
			return nil, nil, err
		}
		tags[tag.id] = tag
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	sceneTags := map[string][]string{}
	rows, err = db.Query(`SELECT DISTINCT scene_id, tag_id FROM scene_tag WHERE provenance='scene' ORDER BY scene_id, tag_id`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			rows.Close()
			return nil, nil, err
		}
		tag, ok := tags[tagID]
		if !ok {
			continue
		}
		tag.scenes++
		tags[tagID] = tag
		sceneTags[sceneID] = append(sceneTags[sceneID], tagID)
	}
	rows.Close()
	return tags, sceneTags, rows.Err()
}

func tagGroupsPayload(db dbx) (jVal, error) {
	groups, err := readTagGroups(db)
	if err != nil {
		return jvNull(), err
	}
	tags, sceneTags, err := tagGroupLibrary(db)
	if err != nil {
		return jvNull(), err
	}
	tagOf := func(tagID string) tagGroupTag {
		if tag, ok := tags[tagID]; ok {
			return tag
		}
		var name string
		_ = db.QueryRow(`SELECT COALESCE(name, '') FROM source_tag WHERE tag_id=?`, tagID).Scan(&name)
		return tagGroupTag{id: tagID, name: name}
	}
	// Scenes per group: the union of its members' scenes.
	union := map[string]int{}
	for _, tagIDs := range sceneTags {
		seen := map[string]bool{}
		for _, tagID := range tagIDs {
			if canonical, ok := groups.canon[tagID]; ok || len(groups.members(tagID)) > 1 {
				if !ok {
					canonical = tagID
				}
				if !seen[canonical] {
					seen[canonical] = true
					union[canonical]++
				}
			}
		}
	}
	groupsOut := jvArr()
	for _, group := range groups.state.Groups {
		members := jvArr()
		for _, tagID := range group {
			members.arr = append(members.arr, tagOf(tagID).json())
		}
		groupsOut.arr = append(groupsOut.arr, jvObj(
			jvKey("tag_id", jvStr(group[0])),
			jvKey("scenes", jvInt(int64(union[group[0]]))),
			jvKey("members", members),
		))
	}

	suggestionsOut, err := tagGroupSuggestions(db, groups, tags, sceneTags)
	if err != nil {
		return jvNull(), err
	}
	// Every groupable tag on a scene, for grouping by hand.
	tagsOut := jvArr()
	byName := sortedTagGroupKeys(tags)
	sort.SliceStable(byName, func(i, j int) bool {
		return strings.ToLower(tags[byName[i]].name) < strings.ToLower(tags[byName[j]].name)
	})
	for _, tagID := range byName {
		if tags[tagID].scenes > 0 && tags[tagID].name != "" {
			tagsOut.arr = append(tagsOut.arr, tags[tagID].json())
		}
	}
	return jvObj(
		jvKey("schema_version", jvInt(apiSchemaVersion)),
		jvKey("groups", groupsOut),
		jvKey("tags", tagsOut),
		jvKey("suggestions", suggestionsOut),
		jvKey("not_same_count", jvInt(int64(len(groups.state.NotSame)))),
	), nil
}

type tagGroupSuggestion struct {
	left, right tagGroupTag
	both        int
	overlap     float64
	contained   float64
	reasons     int
	stashName   string
}

func tagGroupSuggestions(db dbx, groups tagGroups, tags map[string]tagGroupTag, sceneTags map[string][]string) (jVal, error) {
	tagScenes := map[string][]string{}
	for sceneID, tagIDs := range sceneTags {
		for _, tagID := range tagIDs {
			tagScenes[tagID] = append(tagScenes[tagID], sceneID)
		}
	}
	for tagID := range tagScenes {
		sort.Strings(tagScenes[tagID])
	}
	totalScenes := len(sceneTags)
	candidates := map[[2]string]int{}
	stashNames := map[[2]string]string{}
	add := func(a, b string, reason int) {
		if a == b {
			return
		}
		if b < a {
			a, b = b, a
		}
		candidates[[2]string{a, b}] |= reason
	}

	// Overlap and nested names: pair counts over tags with enough scenes.
	index := map[string]int{}
	var ids []string
	for _, tagID := range sortedTagGroupKeys(tags) {
		if tags[tagID].scenes >= tagGroupPairMinScenes {
			index[tagID] = len(ids)
			ids = append(ids, tagID)
		}
	}
	both := map[uint64]int{}
	for _, tagIDs := range sceneTags {
		var present []int
		for _, tagID := range tagIDs {
			if i, ok := index[tagID]; ok {
				present = append(present, i)
			}
		}
		for x := 0; x < len(present); x++ {
			for y := x + 1; y < len(present); y++ {
				a, b := present[x], present[y]
				if b < a {
					a, b = b, a
				}
				both[uint64(a)<<32|uint64(b)]++
			}
		}
	}
	for key, count := range both {
		left, right := tags[ids[key>>32]], tags[ids[key&0xffffffff]]
		overlap := float64(count) / float64(left.scenes+right.scenes-count)
		if min(left.scenes, right.scenes) >= tagGroupMinScenes && overlap >= tagGroupOverlap {
			add(left.id, right.id, tagGroupReasonOverlap)
		}
		contained := float64(count) / float64(min(left.scenes, right.scenes))
		if overlap >= tagGroupNestedOverlap && contained >= tagGroupNestedContained &&
			float64(max(left.scenes, right.scenes)) <= tagGroupNestedMaxShare*float64(totalScenes) &&
			tagGroupNested(left.name, right.name) {
			add(left.id, right.id, tagGroupReasonNested)
		}
	}

	// Same folded name, at any overlap.
	byName := map[string][]string{}
	for _, tagID := range sortedTagGroupKeys(tags) {
		if tags[tagID].scenes >= tagGroupNameMinScenes {
			if key := tagGroupNameKey(tags[tagID].name); key != "" {
				byName[key] = append(byName[key], tagID)
			}
		}
	}
	for _, tagIDs := range byName {
		for x := 0; x < len(tagIDs); x++ {
			for y := x + 1; y < len(tagIDs); y++ {
				add(tagIDs[x], tagIDs[y], tagGroupReasonName)
			}
		}
	}

	// One StashDB tag behind both.
	rows, err := db.Query(`SELECT m.local_tag_id, m.external_tag_id, COALESCE(t.name, '')
FROM tag_taxonomy_match m
LEFT JOIN taxonomy_tag t ON t.snapshot_id=m.snapshot_id AND t.tag_id=m.external_tag_id
WHERE m.snapshot_id=(SELECT value FROM application_meta WHERE key='taxonomy_snapshot_id')
  AND m.external_tag_id IS NOT NULL
ORDER BY m.local_tag_id`)
	if err != nil {
		return jvNull(), err
	}
	byStash := map[string][]string{}
	stashName := map[string]string{}
	for rows.Next() {
		var tagID, externalID, name string
		if err := rows.Scan(&tagID, &externalID, &name); err != nil {
			rows.Close()
			return jvNull(), err
		}
		if tags[tagID].scenes > 0 {
			byStash[externalID] = append(byStash[externalID], tagID)
			stashName[externalID] = name
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	for externalID, tagIDs := range byStash {
		for x := 0; x < len(tagIDs); x++ {
			for y := x + 1; y < len(tagIDs); y++ {
				add(tagIDs[x], tagIDs[y], tagGroupReasonStashDB)
				a, b := tagIDs[x], tagIDs[y]
				if b < a {
					a, b = b, a
				}
				stashNames[[2]string{a, b}] = stashName[externalID]
			}
		}
	}

	notSame := map[[2]string]bool{}
	for _, pair := range groups.state.NotSame {
		notSame[pair] = true
	}
	parents := map[[2]string]bool{}
	rows, err = db.Query(`SELECT tag_id, parent_tag_id FROM tag_parent`)
	if err != nil {
		return jvNull(), err
	}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return jvNull(), err
		}
		parents[[2]string{child, parent}] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}

	var suggestions []tagGroupSuggestion
	for pair, reasons := range candidates {
		if notSame[pair] || groups.of(pair[0]) == groups.of(pair[1]) {
			continue
		}
		left, right := tags[pair[0]], tags[pair[1]]
		count := sortedIntersection(tagScenes[left.id], tagScenes[right.id])
		union := left.scenes + right.scenes - count
		if union == 0 {
			continue
		}
		// The tag that would name the group leads: the general one when one
		// sits under the other, else the bigger.
		swap := right.scenes > left.scenes || (right.scenes == left.scenes && right.id < left.id)
		if parents[[2]string{left.id, right.id}] {
			swap = true
		} else if parents[[2]string{right.id, left.id}] {
			swap = false
		}
		if swap {
			left, right = right, left
		}
		suggestions = append(suggestions, tagGroupSuggestion{
			left: left, right: right, both: count, reasons: reasons, stashName: stashNames[pair],
			overlap:   float64(count) / float64(union),
			contained: float64(count) / float64(max(1, min(left.scenes, right.scenes))),
		})
	}
	// Firm reasons first, then the pairs that change the most scenes.
	sort.Slice(suggestions, func(i, j int) bool {
		a, b := suggestions[i], suggestions[j]
		firmA, firmB := a.reasons != tagGroupReasonNested, b.reasons != tagGroupReasonNested
		if firmA != firmB {
			return firmA
		}
		sizeA, sizeB := min(a.left.scenes, a.right.scenes), min(b.left.scenes, b.right.scenes)
		if sizeA != sizeB {
			return sizeA > sizeB
		}
		return a.left.id+"\x00"+a.right.id < b.left.id+"\x00"+b.right.id
	})
	if len(suggestions) > tagGroupSuggestLimit {
		suggestions = suggestions[:tagGroupSuggestLimit]
	}
	out := jvArr()
	for _, s := range suggestions {
		relation := ""
		if parents[[2]string{s.right.id, s.left.id}] {
			relation = "right_under_left"
		} else if parents[[2]string{s.left.id, s.right.id}] {
			relation = "left_under_right"
		}
		reasons := jvArr()
		for _, reason := range []struct {
			bit  int
			name string
		}{{tagGroupReasonOverlap, "overlap"}, {tagGroupReasonName, "name"}, {tagGroupReasonStashDB, "stashdb"}, {tagGroupReasonNested, "nested"}} {
			if s.reasons&reason.bit != 0 {
				reasons.arr = append(reasons.arr, jvStr(reason.name))
			}
		}
		out.arr = append(out.arr, jvObj(
			jvKey("left", s.left.json()),
			jvKey("right", s.right.json()),
			jvKey("both", jvInt(int64(s.both))),
			jvKey("overlap", jvFloat(math.Round(s.overlap*1000)/1000)),
			jvKey("contained", jvFloat(math.Round(s.contained*1000)/1000)),
			jvKey("same_name", jvBool(s.reasons&tagGroupReasonName != 0)),
			jvKey("reasons", reasons),
			jvKey("stashdb_name", jvStr(s.stashName)),
			jvKey("relation", jvStr(relation)),
		))
	}
	return out, nil
}

// sortedIntersection counts the values two sorted lists share.
func sortedIntersection(a, b []string) int {
	count, i, j := 0, 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			count++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return count
}

func sortedTagGroupKeys(tags map[string]tagGroupTag) []string {
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func writeTagGroups(conn *sql.Conn, state tagGroupState) error {
	raw, err := json.Marshal(normalizeTagGroupState(state))
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), `INSERT INTO application_meta(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, tagGroupsMetaKey, string(raw))
	return err
}

// tagGroupsOperation runs one change to the groups inside a transaction,
// asks for a model update (groups change the features), and returns the
// fresh state with suggestions.
func tagGroupsOperation(pluginDir string, payload jVal, name string,
	change func(conn *sql.Conn, groups tagGroups) (tagGroupState, error)) (jVal, error) {
	return profiledOperation(pluginDir, payload, name, func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		if change != nil {
			ensureAutoWorker(pluginDir, payload, settings, db)
			groups, err := readTagGroups(db)
			if err != nil {
				return jvNull(), err
			}
			err = withTxn(db, func(conn *sql.Conn) error {
				state, err := change(conn, groups)
				if err != nil {
					return err
				}
				if err := writeTagGroups(conn, state); err != nil {
					return err
				}
				return coordinatorRequest(conn, "tag_groups", nowMs())
			})
			if err != nil {
				return jvNull(), err
			}
		}
		return tagGroupsPayload(db)
	})
}

func opGetTagGroups(pluginDir string, payload jVal) (jVal, error) {
	return tagGroupsOperation(pluginDir, payload, "get_tag_groups", nil)
}

// opSetTagGroup treats tag_ids as one, joining any groups they are already
// in. An existing group keeps its canonical tag; a new one is named by the
// tag with the most scenes.
func opSetTagGroup(pluginDir string, payload jVal) (jVal, error) {
	var tagIDs []string
	for _, item := range payload.get("args").get("tag_ids").arr {
		if tagID := strings.TrimSpace(pythonStrOrEmpty(item)); tagID != "" && !slices.Contains(tagIDs, tagID) {
			tagIDs = append(tagIDs, tagID)
		}
	}
	return tagGroupsOperation(pluginDir, payload, "set_tag_group", func(conn *sql.Conn, groups tagGroups) (tagGroupState, error) {
		if len(tagIDs) < 2 {
			return groups.state, fmt.Errorf("a tag group needs two different tags")
		}
		var joined []string
		add := func(tagID string) {
			if !slices.Contains(joined, tagID) {
				joined = append(joined, tagID)
			}
		}
		var kept [][]string
		for _, group := range groups.state.Groups {
			if slices.ContainsFunc(group, func(tagID string) bool { return slices.Contains(tagIDs, tagID) }) {
				for _, tagID := range group {
					add(tagID)
				}
			} else {
				kept = append(kept, group)
			}
		}
		if len(joined) == 0 {
			// New group: a tag the others sit under in Stash names it (the
			// general tag, so its other children keep a fitting parent);
			// otherwise the tag on the most scenes.
			counts := map[string]int{}
			above := map[string]int{}
			for _, tagID := range tagIDs {
				var n int
				if err := conn.QueryRowContext(context.Background(),
					`SELECT count(DISTINCT scene_id) FROM scene_tag WHERE tag_id=? AND provenance='scene'`, tagID).Scan(&n); err != nil {
					return groups.state, err
				}
				counts[tagID] = n
				for _, other := range tagIDs {
					var under int
					if err := conn.QueryRowContext(context.Background(),
						`SELECT count(*) FROM tag_parent WHERE tag_id=? AND parent_tag_id=?`, other, tagID).Scan(&under); err != nil {
						return groups.state, err
					}
					above[tagID] += under
				}
			}
			sorted := append([]string(nil), tagIDs...)
			sort.SliceStable(sorted, func(i, j int) bool {
				if above[sorted[i]] != above[sorted[j]] {
					return above[sorted[i]] > above[sorted[j]]
				}
				return counts[sorted[i]] > counts[sorted[j]]
			})
			tagIDs = sorted
		}
		for _, tagID := range tagIDs {
			add(tagID)
		}
		var notSame [][2]string
		for _, pair := range groups.state.NotSame {
			if !(slices.Contains(joined, pair[0]) && slices.Contains(joined, pair[1])) {
				notSame = append(notSame, pair)
			}
		}
		return tagGroupState{Groups: append(kept, joined), NotSame: notSame}, nil
	})
}

// opSplitTagGroup undoes the group holding tag_id. Its pairs are remembered
// as not the same, so they are not suggested again, unless remember is false
// (Undo right after grouping).
func opSplitTagGroup(pluginDir string, payload jVal) (jVal, error) {
	tagID := strings.TrimSpace(pythonStrOrEmpty(payload.get("args").get("tag_id")))
	remember := payload.get("args").get("remember").kind != jBool || payload.get("args").get("remember").b
	return tagGroupsOperation(pluginDir, payload, "split_tag_group", func(conn *sql.Conn, groups tagGroups) (tagGroupState, error) {
		state := tagGroupState{NotSame: groups.state.NotSame}
		for _, group := range groups.state.Groups {
			if !slices.Contains(group, tagID) {
				state.Groups = append(state.Groups, group)
				continue
			}
			for _, member := range group[1:] {
				if remember {
					state.NotSame = append(state.NotSame, [2]string{group[0], member})
				}
			}
		}
		return state, nil
	})
}

// opNotSameTags dismisses a suggestion: the two tags stay apart. With undo,
// the pair can be suggested again.
func opNotSameTags(pluginDir string, payload jVal) (jVal, error) {
	args := payload.get("args")
	left := strings.TrimSpace(pythonStrOrEmpty(args.get("left_tag_id")))
	right := strings.TrimSpace(pythonStrOrEmpty(args.get("right_tag_id")))
	undo := args.get("undo").kind == jBool && args.get("undo").b
	return tagGroupsOperation(pluginDir, payload, "not_same_tags", func(conn *sql.Conn, groups tagGroups) (tagGroupState, error) {
		if left == "" || right == "" || left == right {
			return groups.state, fmt.Errorf("pick two different tags")
		}
		state := groups.state
		if undo {
			state.NotSame = slices.DeleteFunc(append([][2]string(nil), state.NotSame...), func(pair [2]string) bool {
				return (pair[0] == left && pair[1] == right) || (pair[0] == right && pair[1] == left)
			})
			return state, nil
		}
		state.NotSame = append(append([][2]string(nil), state.NotSame...), [2]string{left, right})
		return state, nil
	})
}

// tagGroupAliasKeys pairs each grouped member's lookup keys ("name:" and,
// for the endpoint, "id:") with its canonical tag's "name:" key, so lookups
// that key external tags by name or StashDB id find the group.
func tagGroupAliasKeys(db dbx, endpoint string) ([][2]string, error) {
	groups, err := readTagGroups(db)
	if err != nil || len(groups.canon) == 0 {
		return nil, err
	}
	names := map[string]string{}
	stashIDs := map[string]string{}
	rows, err := db.Query(`SELECT t.tag_id, COALESCE(t.name, ''), COALESCE(ids.stash_id, '')
FROM source_tag t LEFT JOIN source_tag_stash_id ids ON ids.tag_id=t.tag_id
  AND lower(rtrim(ids.endpoint, '/'))=lower(rtrim(?, '/'))`, endpoint)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tagID, name, stashID string
		if err := rows.Scan(&tagID, &name, &stashID); err != nil {
			rows.Close()
			return nil, err
		}
		names[tagID] = name
		if stashID != "" {
			stashIDs[tagID] = stashID
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var pairs [][2]string
	for _, member := range sortedStringKeys(groups.canon) {
		canonical := names[groups.canon[member]]
		if canonical == "" {
			continue
		}
		key := "name:" + strings.ToLower(canonical)
		if name := names[member]; name != "" {
			pairs = append(pairs, [2]string{key, "name:" + strings.ToLower(name)})
		}
		if stashID := stashIDs[member]; stashID != "" {
			pairs = append(pairs, [2]string{key, "id:" + stashID})
		}
	}
	return pairs, nil
}
