// Tag kinds: one answer, per tag, to what Curator treats it as.
//
// A tag is a theme (what a scene is about: setting, story, role, mood), an
// act, clothing, a performer look, technical (how it is filmed, workflow
// tags) or ignored. Defaults come from fixed name rules, the Ignored tags
// setting, StashDB categories and a short list of acts that are really themes
// (tag_kinds.json); a user's choice for a tag wins over all of them.
//
// Kinds weigh tags on the taste map. A user's choice also sets the tag's
// role for recommendations (tagKindRole); without one, the role keeps its
// own long-standing defaults (resolveTagRole), so recommendations only move
// when the user asks for it.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed tag_kinds.json
var tagKindsJSON []byte

const (
	tagKindTheme     = "theme"
	tagKindAct       = "act"
	tagKindClothing  = "clothing"
	tagKindLook      = "look"
	tagKindTechnical = "technical"
	tagKindIgnore    = "ignore"
)

const tagKindOverridesMetaKey = "tag_kind_overrides"

var tagKindDefaults = func() struct {
	kinds      []string
	categories map[string]string
	themeTags  map[string]bool
} {
	var raw struct {
		Kinds      []string          `json:"kinds"`
		Categories map[string]string `json:"categories"`
		ThemeTags  []string          `json:"theme_tags"`
	}
	if err := json.Unmarshal(tagKindsJSON, &raw); err != nil {
		panic("core: invalid embedded tag_kinds.json: " + err.Error())
	}
	out := struct {
		kinds      []string
		categories map[string]string
		themeTags  map[string]bool
	}{raw.Kinds, raw.Categories, map[string]bool{}}
	for _, name := range raw.ThemeTags {
		out.themeTags[strings.ToLower(name)] = true
	}
	return out
}()

func validTagKind(kind string) bool {
	for _, k := range tagKindDefaults.kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// tagKindRole is the recommendation role a chosen kind stands for.
func tagKindRole(kind string) string {
	switch kind {
	case tagKindLook:
		return "performer_attribute"
	case tagKindTechnical:
		return "quality_technical"
	case tagKindIgnore:
		return "ignored"
	}
	return "content"
}

// readTagKindOverrides returns the user's choices: tag_id -> kind.
func readTagKindOverrides(db dbx) (map[string]string, error) {
	out := map[string]string{}
	var raw string
	err := db.QueryRow(`SELECT value FROM application_meta WHERE key=?`, tagKindOverridesMetaKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var state struct {
		Kinds map[string]string `json:"kinds"`
	}
	if json.Unmarshal([]byte(raw), &state) != nil {
		return out, nil
	}
	for tagID, kind := range state.Kinds {
		if tagID = strings.TrimSpace(tagID); tagID != "" && validTagKind(kind) {
			out[tagID] = kind
		}
	}
	return out, nil
}

func writeTagKindOverrides(conn *sql.Conn, kinds map[string]string) error {
	raw, err := json.Marshal(struct {
		Kinds map[string]string `json:"kinds"`
	}{kinds})
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), `INSERT INTO application_meta(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, tagKindOverridesMetaKey, string(raw))
	return err
}

// tagKindOverridesFingerprint is "" without choices, so libraries without
// any keep their cached features.
func tagKindOverridesFingerprint(kinds map[string]string) string {
	if len(kinds) == 0 {
		return ""
	}
	ids := make([]string, 0, len(kinds))
	for tagID := range kinds {
		ids = append(ids, tagID)
	}
	sort.Strings(ids)
	parts := make([]string, len(ids))
	for i, tagID := range ids {
		parts[i] = tagID + "=" + kinds[tagID]
	}
	return strings.Join(parts, ",")
}

// withTagKindOverride replaces a resolved role with the user's choice.
func withTagKindOverride(result tagRoleResult, kind string) tagRoleResult {
	if kind == "" {
		return result
	}
	return tagRoleResult{tagKindRole(kind), "user_choice:" + kind, result.taxonomy}
}

type tagKindResult struct {
	kind   string
	reason string
}

// resolveTagKinds gives every local tag its kind and the reason for it.
// Order: the user's choice; the Ignored tags setting; fixed name rules; the
// default theme list; the tag's own StashDB category; StashDB's "about the
// performer" tags (people categories, nationalities); performer-look name
// rules; the nearest parent with a known category (or named like one);
// bracketed workflow names; otherwise a theme.
func resolveTagKinds(db dbx) (map[string]tagKindResult, error) {
	overrides, err := readTagKindOverrides(db)
	if err != nil {
		return nil, err
	}
	return resolveTagKindsWith(db, overrides)
}

func resolveTagKindsWith(db dbx, overrides map[string]string) (map[string]tagKindResult, error) {
	ignored := map[string]bool{}
	for _, name := range featureIgnoredTags(db) {
		ignored[name] = true
	}
	names := map[string]string{}
	parents := map[string][]string{}
	category := map[string]string{}
	for _, q := range []struct {
		sql  string
		into func(a, b string)
	}{
		{`SELECT tag_id, coalesce(name, '') FROM source_tag ORDER BY tag_id`, func(a, b string) { names[a] = b }},
		{`SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id`, func(a, b string) { parents[a] = append(parents[a], b) }},
		{`SELECT m.local_tag_id, c.name
FROM tag_taxonomy_match m
JOIN taxonomy_category c ON c.snapshot_id = m.snapshot_id AND c.category_id = m.external_category_id
WHERE m.snapshot_id = (SELECT value FROM application_meta WHERE key = 'taxonomy_snapshot_id')
ORDER BY m.local_tag_id`, func(a, b string) { category[a] = b }},
	} {
		rows, err := db.Query(q.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a, b string
			if err := rows.Scan(&a, &b); err != nil {
				rows.Close()
				return nil, err
			}
			q.into(a, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	describes, err := performerDescribingTagIDs(db, names)
	if err != nil {
		return nil, err
	}
	// A category's kind, by the category's name or a parent tag named like it.
	categoryKind := func(name string) string {
		for cat, kind := range tagKindDefaults.categories {
			if strings.EqualFold(cat, strings.TrimSpace(name)) {
				return kind
			}
		}
		return ""
	}
	ancestors := func(tagID string) []string {
		var out []string
		seen := map[string]bool{tagID: true}
		queue := []string{tagID}
		for len(queue) > 0 {
			t := queue[0]
			queue = queue[1:]
			for _, p := range parents[t] {
				if !seen[p] {
					seen[p] = true
					out = append(out, p)
					queue = append(queue, p)
				}
			}
		}
		return out
	}
	out := make(map[string]tagKindResult, len(names))
	for tagID, name := range names {
		out[tagID] = func() tagKindResult {
			if kind := overrides[tagID]; kind != "" {
				return tagKindResult{kind, "your choice"}
			}
			if ignored[name] {
				return tagKindResult{tagKindIgnore, "Ignored tags setting"}
			}
			folded := strings.ToLower(strings.TrimSpace(name))
			for _, rule := range compiledTagRules {
				if rule.match == "regex" {
					continue
				}
				if (rule.match == "exact" && folded == strings.ToLower(rule.pattern)) ||
					(rule.match == "prefix" && strings.HasPrefix(folded, strings.ToLower(rule.pattern))) {
					if rule.role == "ignored" {
						return tagKindResult{tagKindIgnore, "name rule " + rule.pattern}
					}
					return tagKindResult{tagKindTechnical, "name rule " + rule.pattern}
				}
			}
			if tagKindDefaults.themeTags[folded] {
				return tagKindResult{tagKindTheme, "Curator default: theme"}
			}
			if kind := categoryKind(category[tagID]); kind != "" {
				return tagKindResult{kind, "StashDB: " + category[tagID]}
			}
			if describes[tagID] {
				return tagKindResult{tagKindLook, "StashDB: about the performer"}
			}
			for _, rule := range compiledTagRules {
				if rule.match == "regex" && rule.compiled != nil && rule.role == "performer_attribute" &&
					rule.compiled.MatchString(strings.TrimSpace(name)) {
					return tagKindResult{tagKindLook, "name describes the performer"}
				}
			}
			for _, a := range ancestors(tagID) {
				if kind := categoryKind(category[a]); kind != "" {
					return tagKindResult{kind, fmt.Sprintf("parent %s (StashDB: %s)", names[a], category[a])}
				}
				if kind := categoryKind(names[a]); kind != "" {
					return tagKindResult{kind, "parent " + names[a]}
				}
			}
			if trimmed := strings.TrimSpace(name); strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				return tagKindResult{tagKindTechnical, "bracketed name"}
			}
			// StashDB categories without a kind of their own (Themes, Roles,
			// Locations…) are themes; say so rather than call it a guess.
			if cat := category[tagID]; cat != "" {
				return tagKindResult{tagKindTheme, "StashDB: " + cat}
			}
			return tagKindResult{tagKindTheme, "default"}
		}()
	}
	return out, nil
}

// tagKindsPayload lists every tag used on a scene with its kind, why, the
// kind it would have without the user's choice, and its share of scenes.
func tagKindsPayload(db dbx) (jVal, error) {
	kinds, err := resolveTagKinds(db)
	if err != nil {
		return jvNull(), err
	}
	overrides, err := readTagKindOverrides(db)
	if err != nil {
		return jvNull(), err
	}
	var total int
	if err := db.QueryRow(`SELECT count(*) FROM source_scene`).Scan(&total); err != nil {
		return jvNull(), err
	}
	// The default is what the tag would be without the user's choice.
	// Resolve it before the rows below: the sidecar has one connection.
	var defaults map[string]tagKindResult
	if len(overrides) > 0 {
		defaults, err = resolveTagKindsWithout(db)
		if err != nil {
			return jvNull(), err
		}
	}
	rows, err := db.Query(`
SELECT t.tag_id, coalesce(t.name, ''), count(DISTINCT st.scene_id)
FROM source_tag t JOIN scene_tag st ON st.tag_id = t.tag_id AND st.provenance = 'scene'
GROUP BY t.tag_id ORDER BY 3 DESC, 2, 1`)
	if err != nil {
		return jvNull(), err
	}
	defer rows.Close()
	var items []jVal
	for rows.Next() {
		var tagID, name string
		var scenes int
		if err := rows.Scan(&tagID, &name, &scenes); err != nil {
			return jvNull(), err
		}
		k := kinds[tagID]
		def := k
		if _, chosen := overrides[tagID]; chosen {
			def = defaults[tagID]
		}
		share := 0.0
		if total > 0 {
			share = float64(scenes) / float64(total)
		}
		items = append(items, jvObj(
			jvKey("tag_id", jvStr(tagID)),
			jvKey("name", jvStr(name)),
			jvKey("kind", jvStr(k.kind)),
			jvKey("reason", jvStr(k.reason)),
			jvKey("default_kind", jvStr(def.kind)),
			jvKey("default_reason", jvStr(def.reason)),
			jvKey("chosen", jvBool(overrides[tagID] != "")),
			jvKey("scene_count", jvInt(int64(scenes))),
			jvKey("share", jvFloat(share)),
		))
	}
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	kindList := make([]jVal, len(tagKindDefaults.kinds))
	for i, k := range tagKindDefaults.kinds {
		kindList[i] = jvStr(k)
	}
	return jvObj(
		jvKey("kinds", jvArr(kindList...)),
		jvKey("scene_count", jvInt(int64(total))),
		jvKey("tags", jvArr(items...)),
	), nil
}

// resolveTagKindsWithout resolves kinds as if the user had chosen nothing.
func resolveTagKindsWithout(db dbx) (map[string]tagKindResult, error) {
	return resolveTagKindsWith(db, map[string]string{})
}

func opGetTagKinds(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_tag_kinds", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		return tagKindsPayload(db)
	})
}

// opSetTagKind sets (kind) or clears (kind empty or null) the user's choice
// for one tag, asks for a model update, and returns the fresh list.
func opSetTagKind(pluginDir string, payload jVal) (jVal, error) {
	args := payload.get("args")
	tagID := strings.TrimSpace(pythonStrOrEmpty(args.get("tag_id")))
	kind := strings.TrimSpace(pythonStrOrEmpty(args.get("kind")))
	return profiledOperation(pluginDir, payload, "set_tag_kind", func(settings jVal) (jVal, error) {
		if tagID == "" {
			return jvNull(), fmt.Errorf("tag_id is required")
		}
		if kind != "" && !validTagKind(kind) {
			return jvNull(), fmt.Errorf("unknown tag kind %q", kind)
		}
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		ensureAutoWorker(pluginDir, payload, settings, db)
		kinds, err := readTagKindOverrides(db)
		if err != nil {
			return jvNull(), err
		}
		err = withTxn(db, func(conn *sql.Conn) error {
			if kind == "" {
				delete(kinds, tagID)
			} else {
				kinds[tagID] = kind
			}
			if err := writeTagKindOverrides(conn, kinds); err != nil {
				return err
			}
			return coordinatorRequest(conn, "tag_kinds", nowMs())
		})
		if err != nil {
			return jvNull(), err
		}
		return tagKindsPayload(db)
	})
}
