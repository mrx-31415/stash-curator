// Plugin settings application and config merge/validation — a port of
// backend.py's _apply_plugin_settings and CuratorAPI._validate_config. The
// byte-level contract is preserved: config_json is written with sorted keys
// (json.dumps(sort_keys=True)) and the merged config follows Python dict
// insertion order.
package main

import (
	"fmt"
	"strconv"
	"strings"
)

// defaultPluginConfig mirrors curator/api.py DEFAULT_PLUGIN_CONFIG in
// insertion order (get_config and config() output key order).
var defaultPluginConfig = jvObj(
	jvKey("page_size", jvInt(20)),
	jvKey("recommendation_endless_scroll", jvBool(false)),
	jvKey("diversity_enabled", jvBool(true)),
	jvKey("rotation_cooldown_days", jvInt(7)),
	jvKey("sync_page_size", jvInt(250)),
	jvKey("debounce_ms", jvInt(2000)),
	jvKey("model_update_event_threshold", jvInt(5)),
	jvKey("model_update_max_wait_minutes", jvInt(30)),
	jvKey("model_update_min_interval_minutes", jvInt(60)),
	jvKey("prune_tag_name", jvStr("[Prune]")),
	jvKey("ignored_tags", jvStr("")),
	jvKey("new_arrivals_include_unorganized", jvBool(false)),
	jvKey("min_video_height", jvInt(0)),
	jvKey("scene_hooks", jvBool(false)),
	jvKey("scene_hook_threads", jvInt(2)),
	jvKey("performer_takes", jvBool(false)),
	jvKey("performer_facts", jvBool(false)),
	jvKey("together_excluded_tags", jvArr()),
	jvKey("matchup_excluded_tags", jvArr()),
	jvKey("matchup_skip_excluded_performers", jvBool(false)),
	jvKey("moods", jvArr(jvObj(jvKey("id", jvStr("together")), jvKey("name", jvStr("Together")), jvKey("excluded_tags", jvArr())))),
	jvKey("lane_groups", jvArr()),
	jvKey("lane_group_size", jvInt(50)),
	jvKey("expand_horizon_days", jvInt(90)),
	jvKey("expand_gender", jvStr("FEMALE")),
	jvKey("expand_wildcard", jvBool(false)),
	jvKey("expand_candidate_limit", jvInt(1000)),
	jvKey("expand_similar_seed_top_k", jvInt(20)),
	jvKey("expand_similar_seed_per_favorite", jvInt(5)),
	jvKey("auto_tasks_enabled", jvBool(false)),
	jvKey("schedule_expand_refresh_enabled", jvBool(false)),
	jvKey("schedule_expand_refresh_interval_hours", jvInt(24)),
	jvKey("schedule_expand_refresh_at_hour", jvNull()),
	jvKey("schedule_sync_build_enabled", jvBool(false)),
	jvKey("schedule_sync_build_interval_hours", jvInt(24)),
	jvKey("schedule_sync_build_at_hour", jvNull()),
	jvKey("schedule_backup_enabled", jvBool(false)),
	jvKey("schedule_backup_interval_hours", jvInt(24)),
	jvKey("schedule_backup_at_hour", jvNull()),
	jvKey("whisparr_sweep_enabled", jvBool(true)),
	jvKey("whisparr_sweep_interval_minutes", jvInt(15)),
	jvKey("whisparr_sweep_batch_size", jvInt(3)),
	jvKey("whisparr_sweep_give_up_days", jvInt(60)),
)

type settingConv int

const (
	convInt settingConv = iota
	convFloat
	convStr
	convBool
)

// settingMapping mirrors backend.py's _apply_plugin_settings mapping:
// Stash setting name → (sidecar config key, converter).
var settingMapping = []struct {
	source string
	key    string
	conv   settingConv
}{
	{"pageSize", "page_size", convInt},
	{"recommendationEndlessScroll", "recommendation_endless_scroll", convBool},
	{"rotationCooldownDays", "rotation_cooldown_days", convInt},
	{"syncPageSize", "sync_page_size", convInt},
	{"modelUpdateEventThreshold", "model_update_event_threshold", convInt},
	{"modelUpdateMaxWaitMinutes", "model_update_max_wait_minutes", convFloat},
	{"modelUpdateMinIntervalMinutes", "model_update_min_interval_minutes", convFloat},
	{"pruneTagName", "prune_tag_name", convStr},
	{"ignoredTags", "ignored_tags", convStr},
	{"newArrivalsIncludeUnorganized", "new_arrivals_include_unorganized", convBool},
	{"minVideoHeight", "min_video_height", convInt},
	{"sceneHooks", "scene_hooks", convBool},
	{"sceneHookThreads", "scene_hook_threads", convInt},
	{"performerTakes", "performer_takes", convBool},
	{"performerFacts", "performer_facts", convBool},
	{"expandHorizonDays", "expand_horizon_days", convInt},
	{"expandGender", "expand_gender", convStr},
	{"expandWildcard", "expand_wildcard", convBool},
	{"expandCandidateLimit", "expand_candidate_limit", convInt},
	{"expandSimilarSeedTopK", "expand_similar_seed_top_k", convInt},
	{"expandSimilarSeedPerFavorite", "expand_similar_seed_per_favorite", convInt},
	{"autoTasksEnabled", "auto_tasks_enabled", convBool},
	{"scheduleExpandRefreshEnabled", "schedule_expand_refresh_enabled", convBool},
	{"scheduleExpandRefreshIntervalHours", "schedule_expand_refresh_interval_hours", convFloat},
	{"scheduleExpandRefreshAtHour", "schedule_expand_refresh_at_hour", convInt},
	{"scheduleSyncBuildEnabled", "schedule_sync_build_enabled", convBool},
	{"scheduleSyncBuildIntervalHours", "schedule_sync_build_interval_hours", convFloat},
	{"scheduleSyncBuildAtHour", "schedule_sync_build_at_hour", convInt},
	{"scheduleBackupEnabled", "schedule_backup_enabled", convBool},
	{"scheduleBackupIntervalHours", "schedule_backup_interval_hours", convFloat},
	{"scheduleBackupAtHour", "schedule_backup_at_hour", convInt},
	{"whisparrSweepEnabled", "whisparr_sweep_enabled", convBool},
	{"whisparrSweepIntervalMinutes", "whisparr_sweep_interval_minutes", convFloat},
	{"whisparrSweepBatchSize", "whisparr_sweep_batch_size", convInt},
	{"whisparrSweepGiveUpDays", "whisparr_sweep_give_up_days", convInt},
}

func convertSetting(v jVal, conv settingConv) (jVal, error) {
	switch conv {
	case convInt:
		n, err := pythonIntErr(v)
		if err != nil {
			return jvNull(), err
		}
		return jvInt(n), nil
	case convFloat:
		f, err := pythonFloat(v)
		if err != nil {
			return jvNull(), err
		}
		return jvFloat(f), nil
	case convStr:
		return jvStr(v.asString()), nil
	case convBool:
		return jvBool(v.truthy()), nil
	}
	return jvNull(), fmt.Errorf("unknown setting conversion")
}

// pythonIntErr implements Python's int() on decoded JSON values: ints
// verbatim, floats truncated toward zero, strings parsed, booleans 1/0.
func pythonIntErr(v jVal) (int64, error) {
	switch v.kind {
	case jNum:
		if !strings.ContainsAny(v.num, ".eE") {
			return strconv.ParseInt(v.num, 10, 64)
		}
		f, err := strconv.ParseFloat(v.num, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid literal for int(): %s", v.num)
		}
		return int64(f), nil
	case jStr:
		n, err := strconv.ParseInt(strings.TrimSpace(v.s), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid literal for int() with base 10: %q", v.s)
		}
		return n, nil
	case jBool:
		if v.b {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("int() argument must be a number or string")
}

// pythonInt is pythonIntErr with errors collapsed to zero (callers that only
// accept well-formed payloads).
func pythonInt(v jVal) int64 {
	n, _ := pythonIntErr(v)
	return n
}

func pythonFloat(v jVal) (float64, error) {
	switch v.kind {
	case jNum:
		return strconv.ParseFloat(v.num, 64)
	case jStr:
		return strconv.ParseFloat(strings.TrimSpace(v.s), 64)
	case jBool:
		if v.b {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("could not convert value to float")
}

// applyPluginSettings mirrors backend.py's _apply_plugin_settings.
func applyPluginSettings(db dbx, settings jVal, nowMs int64) error {
	if settings.kind != jObj {
		return nil
	}
	overrides := jvObj()
	for _, item := range settingMapping {
		v := settings.get(item.source)
		if v.kind == jNull || (v.kind == jStr && v.s == "") {
			continue // settings.get(source) not in (None, "")
		}
		converted, err := convertSetting(v, item.conv)
		if err != nil {
			return err
		}
		overrides.set(item.key, converted)
	}
	if settings.has("diversityDisabled") {
		overrides.set("diversity_enabled", jvBool(!settings.get("diversityDisabled").truthy()))
	}
	if len(overrides.obj) == 0 {
		return nil
	}
	var configJSON string
	var updatedAtMs int64
	err := db.QueryRow(`SELECT config_json, updated_at_ms FROM curator_config WHERE singleton=1`).
		Scan(&configJSON, &updatedAtMs)
	if err != nil {
		return err
	}
	current, err := parseJSON([]byte(configJSON))
	if err != nil {
		return err
	}
	merged := mergeObjects(current, overrides)
	effective := mergeObjects(defaultPluginConfig, current)
	validated := mergeObjects(effective, overrides)
	if err := validateConfig(validated); err != nil {
		return err
	}
	if deepEqual(merged, current) {
		return nil
	}
	_, err = db.Exec(`UPDATE curator_config SET config_json=?, updated_at_ms=? WHERE singleton=1`,
		merged.marshalSortedKeys(), nowMs)
	return err
}

// sidecarConfig mirrors CuratorAPI.config(): {**DEFAULT_PLUGIN_CONFIG, **stored}.
func sidecarConfig(db dbx) (jVal, error) {
	var configJSON string
	var updatedAtMs int64
	err := db.QueryRow(`SELECT config_json, updated_at_ms FROM curator_config WHERE singleton=1`).
		Scan(&configJSON, &updatedAtMs)
	if err != nil {
		return jvNull(), err
	}
	stored, err := parseJSON([]byte(configJSON))
	if err != nil {
		return jvNull(), err
	}
	config := mergeObjects(defaultPluginConfig, stored)
	return jvObj(
		jvKey("schema_version", jvInt(2)),
		jvKey("config", config),
		jvKey("updated_at_ms", jvInt(updatedAtMs)),
	), nil
}

// validateConfig mirrors CuratorAPI._validate_config, including the exact
// error messages the Python side raises.
func validateConfig(values jVal) error {
	if values.has("saved_filters") {
		filters := values.get("saved_filters")
		if filters.kind != jObj {
			return fmt.Errorf("saved_filters must be an object")
		}
		for _, scope := range filters.obj {
			if scope.key != "recommendations" && scope.key != "similar" && scope.key != "expand" && scope.key != "hunt" {
				return fmt.Errorf("unknown saved filter scope")
			}
			presets, def := scope.val.get("presets"), scope.val.get("default")
			if scope.val.kind != jObj || presets.kind != jObj {
				return fmt.Errorf("saved filter scope needs a presets object")
			}
			for _, preset := range presets.obj {
				if strings.TrimSpace(preset.key) == "" || preset.val.kind != jObj {
					return fmt.Errorf("saved filters need a nonempty name and an object value")
				}
			}
			if def.kind != jNull && (def.kind != jStr || !presets.has(def.s)) {
				return fmt.Errorf("saved filter default must name an existing preset")
			}
		}
	}
	if values.has("moods") {
		moods := values.get("moods")
		if moods.kind != jArr || len(moods.arr) > 50 {
			return fmt.Errorf("moods must be a list of at most 50 moods")
		}
		ids, names := map[string]bool{}, map[string]bool{}
		for _, mood := range moods.arr {
			id, name := mood.get("id"), mood.get("name")
			if mood.kind != jObj || id.kind != jStr || id.s == "" || len(id.s) > 128 || name.kind != jStr || strings.TrimSpace(name.s) == "" || len(name.s) > 80 || mood.get("excluded_tags").kind != jArr {
				return fmt.Errorf("each mood needs a string id, a name, and an excluded_tags list")
			}
			nameKey := strings.ToLower(strings.TrimSpace(name.s))
			if ids[id.s] || names[nameKey] {
				return fmt.Errorf("mood ids and names must be unique")
			}
			ids[id.s], names[nameKey] = true, true
			if err := validateConfig(jvObj(jvKey("together_excluded_tags", mood.get("excluded_tags")))); err != nil {
				return err
			}
			if mood.has("included_tags") && !validMoodTags(mood.get("included_tags")) {
				return fmt.Errorf("a mood's included_tags must be a list of at most 50 tags with an id and a name")
			}
			if match := mood.get("included_match"); match.kind != jNull && (match.kind != jStr || match.s != "all" && match.s != "any") {
				return fmt.Errorf("a mood's included_match must be \"all\" or \"any\"")
			}
			if _, err := readMoodRanges(mood); err != nil {
				return err
			}
		}
	}
	if err := validateLaneGroups(values); err != nil {
		return err
	}
	if err := validateMatchupExcludedTags(values); err != nil {
		return err
	}
	if tags := values.get("together_excluded_tags"); tags.kind != jNull {
		if tags.kind != jArr || len(tags.arr) > 50 {
			return fmt.Errorf("together_excluded_tags must be a list of at most 50 tags")
		}
		for _, tag := range tags.arr {
			if tag.kind != jObj || tag.get("id").kind != jStr || tag.get("id").s == "" || tag.get("name").kind != jStr || tag.get("name").s == "" {
				return fmt.Errorf("together_excluded_tags entries must have nonempty string id and name")
			}
		}
	}
	if v := values.get("diversity_enabled"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("diversity_enabled must be true or false")
	}
	if v := values.get("recommendation_endless_scroll"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("recommendation_endless_scroll must be true or false")
	}
	if v := values.get("new_arrivals_include_unorganized"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("new_arrivals_include_unorganized must be true or false")
	}
	if v := values.get("scene_hooks"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("scene_hooks must be true or false")
	}
	if v := values.get("scene_hook_threads"); v.kind != jNull && (!isJSONInt(v) || pythonInt(v) < 1 || pythonInt(v) > 8) {
		return fmt.Errorf("scene_hook_threads must be a whole number from 1 to 8")
	}
	if v := values.get("performer_takes"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("performer_takes must be true or false")
	}
	if v := values.get("performer_facts"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("performer_facts must be true or false")
	}
	if v := values.get("min_video_height"); v.kind != jNull {
		valid := false
		if isJSONInt(v) {
			for _, choice := range minVideoHeightChoices {
				valid = valid || pythonInt(v) == choice
			}
		}
		if !valid {
			return fmt.Errorf("min_video_height must be 0, 480, 720, 1080 or 2160")
		}
	}
	for _, key := range []string{"schedule_expand_refresh_at_hour", "schedule_sync_build_at_hour", "schedule_backup_at_hour"} {
		v := values.get(key)
		if v.kind == jNull {
			continue
		}
		if !isJSONInt(v) || pythonInt(v) < 0 || pythonInt(v) > 23 {
			return fmt.Errorf("%s must be an integer from 0 to 23", key)
		}
	}
	if v := values.get("whisparr_sweep_enabled"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("whisparr_sweep_enabled must be true or false")
	}
	if v := values.get("whisparr_sweep_interval_minutes"); v.kind != jNull {
		if f, err := pythonFloat(v); v.kind != jNum || err != nil || f < 5 || f > 24*60 {
			return fmt.Errorf("whisparr_sweep_interval_minutes must be between 5 and 1440")
		}
	}
	if v := values.get("whisparr_sweep_batch_size"); v.kind != jNull {
		if !isJSONInt(v) || pythonInt(v) < 1 || pythonInt(v) > 50 {
			return fmt.Errorf("whisparr_sweep_batch_size must be an integer from 1 to 50")
		}
	}
	if v := values.get("whisparr_sweep_give_up_days"); v.kind != jNull {
		if !isJSONInt(v) || pythonInt(v) < 1 || pythonInt(v) > 365 {
			return fmt.Errorf("whisparr_sweep_give_up_days must be an integer from 1 to 365")
		}
	}
	for _, key := range []string{"page_size", "sync_page_size"} {
		v := values.get(key)
		if v.kind == jNull {
			continue
		}
		if !isJSONInt(v) {
			return fmt.Errorf("%s must be an integer from 1 to 500", key)
		}
		n := pythonInt(v)
		if n < 1 || n > 500 {
			return fmt.Errorf("%s must be an integer from 1 to 500", key)
		}
	}
	if v := values.get("rotation_cooldown_days"); v.kind != jNull {
		if !isJSONInt(v) || pythonInt(v) < 1 || pythonInt(v) > 30 {
			return fmt.Errorf("rotation_cooldown_days must be an integer from 1 to 30")
		}
	}
	if v := values.get("debounce_ms"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("debounce_ms must be an integer from 0 to 60000")
		}
		n := pythonInt(v)
		if n < 0 || n > 60_000 {
			return fmt.Errorf("debounce_ms must be an integer from 0 to 60000")
		}
	}
	if v := values.get("model_update_event_threshold"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("model_update_event_threshold must be an integer from 1 to 100")
		}
		n := pythonInt(v)
		if n < 1 || n > 100 {
			return fmt.Errorf("model_update_event_threshold must be an integer from 1 to 100")
		}
	}
	for _, key := range []string{"model_update_max_wait_minutes", "model_update_min_interval_minutes"} {
		v := values.get(key)
		if v.kind == jNull {
			continue
		}
		if !isJSONNumber(v) {
			return fmt.Errorf("%s must be between 1 and 1440", key)
		}
		f, err := pythonFloat(v)
		if err != nil || f < 1 || f > 24*60 {
			return fmt.Errorf("%s must be between 1 and 1440", key)
		}
	}
	if v := values.get("prune_tag_name"); v.kind != jNull {
		if v.kind != jStr || strings.TrimSpace(v.s) == "" || len(v.s) > 100 {
			return fmt.Errorf("prune_tag_name must be a non-empty string up to 100 characters")
		}
	}
	if v := values.get("ignored_tags"); v.kind != jNull && v.kind != jStr {
		return fmt.Errorf("ignored_tags must be a comma-separated string")
	}
	if v := values.get("expand_horizon_days"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("expand_horizon_days must be an integer from 1 to 3650")
		}
		n := pythonInt(v)
		if n < 1 || n > 3650 {
			return fmt.Errorf("expand_horizon_days must be an integer from 1 to 3650")
		}
	}
	if v := values.get("expand_gender"); v.kind != jNull && v.kind != jStr {
		return fmt.Errorf("expand_gender must be a string")
	}
	if v := values.get("expand_wildcard"); v.kind != jNull && v.kind != jBool {
		return fmt.Errorf("expand_wildcard must be true or false")
	}
	if v := values.get("expand_candidate_limit"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("expand_candidate_limit must be an integer from 100 to 10000")
		}
		n := pythonInt(v)
		if n < 100 || n > 10000 {
			return fmt.Errorf("expand_candidate_limit must be an integer from 100 to 10000")
		}
	}
	if v := values.get("expand_similar_seed_top_k"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("expand_similar_seed_top_k must be an integer from 0 to 200")
		}
		n := pythonInt(v)
		if n < 0 || n > 200 {
			return fmt.Errorf("expand_similar_seed_top_k must be an integer from 0 to 200")
		}
	}
	if v := values.get("expand_similar_seed_per_favorite"); v.kind != jNull {
		if !isJSONInt(v) {
			return fmt.Errorf("expand_similar_seed_per_favorite must be an integer from 0 to 50")
		}
		n := pythonInt(v)
		if n < 0 || n > 50 {
			return fmt.Errorf("expand_similar_seed_per_favorite must be an integer from 0 to 50")
		}
	}
	return nil
}

// isJSONInt distinguishes integer JSON tokens from float tokens the way
// Python's json.loads does (int vs float).
func isJSONInt(v jVal) bool {
	return v.kind == jNum && !strings.ContainsAny(v.num, ".eE")
}

func isJSONNumber(v jVal) bool {
	return v.kind == jNum
}
