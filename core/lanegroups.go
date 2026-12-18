// Lanes as Stash groups. Each lane (optionally with a mood) picked in
// Settings is kept as a Stash group holding its top scenes in order, so apps
// that only talk to Stash can play them. Curator changes only groups it
// created whose name is still the one it gave them.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const (
	laneGroupsTask = "sync-groups"
	// A sync edits scenes in Stash, so the ones that follow model updates are
	// spaced out. One asked for by hand always runs.
	laneGroupsIntervalMs = 6 * 3_600_000
	// Stash runs every plugin's scene hooks for each scene a write edits
	// before it answers, so writes stay small and may take long.
	laneGroupsBatch   = 10
	laneGroupsPasses  = 3
	laneGroupSynopsis = "Kept up to date by Stash Curator, which replaces changes made here. Rename the group to keep it as it is."
)

const findLaneGroupQuery = `query CuratorFindLaneGroup($id: ID!) { findGroup(id: $id) { id name } }`
const laneGroupCoverQuery = `query CuratorLaneGroupCover($id: ID!) { findGroup(id: $id) { front_image_path } }`
const createLaneGroupQuery = `mutation CuratorCreateLaneGroup($input: GroupCreateInput!) { groupCreate(input: $input) { id } }`
const updateLaneGroupQuery = `mutation CuratorUpdateLaneGroup($input: GroupUpdateInput!) { groupUpdate(input: $input) { id } }`
const destroyLaneGroupQuery = `mutation CuratorDestroyLaneGroup($input: GroupDestroyInput!) { groupDestroy(input: $input) }`
const laneGroupMembersQuery = `query CuratorLaneGroupMembers($groups: [ID!]) {
  findScenes(filter: {per_page: -1}, scene_filter: {groups: {value: $groups, modifier: INCLUDES}}) { scenes { id } }
}`
const sceneGroupsQuery = `query CuratorSceneGroups($ids: [Int!]) {
  findScenes(filter: {per_page: -1}, scene_ids: $ids) { scenes { id groups { group { id } scene_index } } }
}`
const removeLaneGroupScenesQuery = `mutation CuratorRemoveLaneGroupScenes($input: BulkSceneUpdateInput!) { bulkSceneUpdate(input: $input) { id } }`
const setSceneGroupsQuery = `mutation CuratorSetSceneGroups($input: [SceneUpdateInput!]!) { scenesUpdate(input: $input) { id } }`

var laneGroupWriteTimeout = 2 * time.Minute

var laneLabels = map[string]string{
	"for_you": "For You", "best_bets": "Best Bets", "new_arrivals": "New Arrivals", "revisit": "Revisit",
	"stretch": "Stretch", "blind_spots": "Blind Spots", "dormant": "Dormant",
}

type laneGroup struct {
	lane, moodID string
	groupID      string
	name         string
	mood         jVal
}

func laneGroupName(lane, mood string) string {
	name := "Curator: " + laneLabels[lane]
	if mood != "" {
		name += " · " + mood
	}
	return name
}

// moodName reads the mood back from the name Curator gave the group.
func (g laneGroup) moodName() string {
	return strings.TrimPrefix(strings.TrimPrefix(g.name, laneGroupName(g.lane, "")), " · ")
}

// wantedLaneGroups reads the lanes to mirror. One whose mood was deleted is
// no longer wanted: without the mood it would show scenes the mood hid.
func wantedLaneGroups(config jVal) []laneGroup {
	var wanted []laneGroup
	for _, item := range config.get("lane_groups").arr {
		group := laneGroup{lane: item.get("lane").asString()}
		group.name = laneGroupName(group.lane, "")
		if id := item.get("mood_id").asString(); id != "" {
			mood, found := selectedMood(config, id)
			if found == "" {
				continue
			}
			group.moodID, group.mood = id, mood
			group.name = laneGroupName(group.lane, mood.get("name").asString())
		}
		wanted = append(wanted, group)
	}
	return wanted
}

func storedLaneGroups(db dbx) (map[[2]string]laneGroup, error) {
	rows, err := db.Query(`SELECT lane, mood_id, group_id, name FROM lane_group`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[[2]string]laneGroup{}
	for rows.Next() {
		var g laneGroup
		if err := rows.Scan(&g.lane, &g.moodID, &g.groupID, &g.name); err != nil {
			return nil, err
		}
		stored[[2]string{g.lane, g.moodID}] = g
	}
	return stored, rows.Err()
}

// validateLaneGroups checks the lane_groups and lane_group_size settings.
func validateLaneGroups(values jVal) error {
	if groups := values.get("lane_groups"); groups.kind != jNull {
		if groups.kind != jArr || len(groups.arr) > 20 {
			return fmt.Errorf("lane_groups must be a list of at most 20 lanes")
		}
		seen := map[[2]string]bool{}
		for _, item := range groups.arr {
			lane, mood := item.get("lane"), item.get("mood_id")
			if item.kind != jObj || lane.kind != jStr || !slateLanes[lane.s] || mood.kind != jStr {
				return fmt.Errorf("each lane group needs a known lane and a mood_id string")
			}
			key := [2]string{lane.s, mood.s}
			if seen[key] {
				return fmt.Errorf("lane groups must be unique")
			}
			seen[key] = true
		}
	}
	if size := values.get("lane_group_size"); size.kind != jNull {
		if !isJSONInt(size) || pythonInt(size) < 1 || pythonInt(size) > 200 {
			return fmt.Errorf("lane_group_size must be an integer from 1 to 200")
		}
	}
	return nil
}

// enqueueLaneGroups queues a sync after a model update, when lanes are
// mirrored and the last sync was long enough ago. The update has already
// succeeded, so a failure here only warns.
func enqueueLaneGroups(db dbx, payload jVal) {
	if err := func() error {
		config, err := sidecarConfig(db)
		if err != nil {
			return err
		}
		stored, err := storedLaneGroups(db)
		if err != nil || (len(stored) == 0 && len(wantedLaneGroups(config.get("config"))) == 0) {
			return err
		}
		now := nowMs()
		recent, err := scanExists(db, `SELECT 1 FROM curator_job
WHERE job_type=? AND state='complete' AND finished_at_ms>? LIMIT 1`, laneGroupsTask, now-laneGroupsIntervalMs)
		if err != nil || recent {
			return err
		}
		_, err = enqueueTask(db, laneGroupsTask, jvObj(
			jvKey("server_connection", payload.get("server_connection")), jvKey("args", jvObj())), now, false)
		return err
	}(); err != nil {
		warnLog("Stash groups were not queued: " + err.Error())
	}
}

func taskLaneGroups(db dbx, payload jVal) (jVal, error) {
	base, headers := stashConnection(payload)
	infoLog("Updating Stash groups from your lanes")
	groups, changed := 0, 0
	// Settings saved during a sync can't queue another one, so look again.
	previous := ""
	for pass := 0; pass < 5; pass++ {
		config, err := sidecarConfig(db)
		if err != nil {
			return jvNull(), err
		}
		cfg := config.get("config")
		settings := jvObj(jvKey("g", cfg.get("lane_groups")), jvKey("n", cfg.get("lane_group_size")), jvKey("m", cfg.get("moods"))).marshalCompact()
		if settings == previous {
			break
		}
		previous = settings
		count, err := syncLaneGroups(db, base, headers, cfg)
		if err != nil {
			return jvNull(), err
		}
		groups = len(wantedLaneGroups(cfg))
		changed += count
	}
	return jvObj(jvKey("groups", jvInt(int64(groups))), jvKey("changed_scenes", jvInt(int64(changed)))), nil
}

// syncLaneGroups brings Stash's groups in line with the settings and returns
// how many scenes it edited.
func syncLaneGroups(db dbx, base string, headers map[string]string, cfg jVal) (int, error) {
	stored, err := storedLaneGroups(db)
	if err != nil {
		return 0, err
	}
	wanted := wantedLaneGroups(cfg)
	modelID := ""
	if len(wanted) > 0 {
		if modelID, err = currentModelID(db); err != nil {
			return 0, err
		}
		if modelID == "" {
			return 0, fmt.Errorf("no published model; build recommendations first")
		}
	}
	keep := map[[2]string]bool{}
	for _, group := range wanted {
		keep[[2]string{group.lane, group.moodID}] = true
	}
	for key, group := range stored {
		if keep[key] {
			continue
		}
		ours, err := ownsLaneGroup(base, headers, group)
		if err != nil {
			return 0, err
		}
		if ours {
			if _, err := graphqlQuery(base, headers, destroyLaneGroupQuery,
				jvObj(jvKey("input", jvObj(jvKey("id", jvStr(group.groupID)))))); err != nil {
				return 0, err
			}
		}
		if err := execImmediate(db, `DELETE FROM lane_group WHERE lane=? AND mood_id=?`, group.lane, group.moodID); err != nil {
			return 0, err
		}
	}
	changed := 0
	var slow error
	size := pythonInt(cfg.get("lane_group_size"))
	for i, group := range wanted {
		progressLog(0.05 + 0.9*float64(i)/float64(len(wanted)))
		var filter func(string) bool
		if group.moodID != "" {
			if filter, err = moodSceneFilter(db, group.mood); err != nil {
				return changed, err
			}
		}
		built, err := recommend(db, modelID, group.lane, size, cfg.get("diversity_enabled").truthy(), 0, filter)
		if err != nil {
			return changed, err
		}
		var sceneIDs []string
		for _, item := range built.items {
			sceneIDs = append(sceneIDs, item.sceneID)
		}
		if int64(len(sceneIDs)) > size {
			sceneIDs = sceneIDs[:size]
		}
		previous := stored[[2]string{group.lane, group.moodID}]
		groupID, err := ensureLaneGroup(db, base, headers, group, previous)
		if err != nil {
			return changed, err
		}
		// A group works without its cover, and the next sync tries again.
		if err := coverLaneGroup(base, headers, groupID, group, previous); err != nil {
			warnLog("Could not set the cover of " + group.name + ": " + err.Error())
		}
		count, err := fillLaneGroup(base, headers, groupID, sceneIDs)
		changed += count
		if isRequestTimeout(err) {
			// The other groups may still fit in time.
			warnLog(group.name + ": " + err.Error())
			if slow == nil {
				slow = fmt.Errorf("%s: %w", group.name, err)
			}
			continue
		}
		if err != nil {
			return changed, err
		}
	}
	return changed, slow
}

// ownsLaneGroup reports whether the group is still in Stash under the name
// Curator gave it. A renamed group is the user's, and after a Stash reset the
// id may belong to another group altogether.
func ownsLaneGroup(base string, headers map[string]string, group laneGroup) (bool, error) {
	if group.groupID == "" {
		return false, nil
	}
	data, err := graphqlQuery(base, headers, findLaneGroupQuery, jvObj(jvKey("id", jvStr(group.groupID))))
	if err != nil {
		return false, err
	}
	found := data.get("findGroup")
	return found.kind == jObj && found.get("name").asString() == group.name, nil
}

func ensureLaneGroup(db dbx, base string, headers map[string]string, group, stored laneGroup) (string, error) {
	ours, err := ownsLaneGroup(base, headers, stored)
	if err != nil {
		return "", err
	}
	id := stored.groupID
	switch {
	case ours && stored.name == group.name:
		return id, nil
	case ours:
		// The mood was renamed.
		_, err = graphqlQuery(base, headers, updateLaneGroupQuery,
			jvObj(jvKey("input", jvObj(jvKey("id", jvStr(id)), jvKey("name", jvStr(group.name))))))
	default:
		var data jVal
		data, err = graphqlQuery(base, headers, createLaneGroupQuery, jvObj(jvKey("input", jvObj(
			jvKey("name", jvStr(group.name)), jvKey("synopsis", jvStr(laneGroupSynopsis))))))
		id = data.get("groupCreate").get("id").asString()
	}
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("Stash did not return the group %q", group.name)
	}
	return id, withTxn(db, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO lane_group(lane, mood_id, group_id, name) VALUES (?, ?, ?, ?)
ON CONFLICT(lane, mood_id) DO UPDATE SET group_id=excluded.group_id, name=excluded.name`, group.lane, group.moodID, id, group.name)
		return err
	})
}

// fillLaneGroup makes the group hold exactly these scenes, numbered in order,
// editing only scenes that are out of place and keeping their other groups.
// A write that runs out of time may still finish in Stash, so the rest goes
// on, and another pass reads what landed and writes what is still missing.
func fillLaneGroup(base string, headers map[string]string, groupID string, sceneIDs []string) (int, error) {
	changed := 0
	for pass := 1; ; pass++ {
		count, slow, err := fillLaneGroupPass(base, headers, groupID, sceneIDs)
		changed += count
		if err != nil || slow == nil {
			return changed, err
		}
		if pass == laneGroupsPasses {
			return changed, fmt.Errorf("Stash took longer than %s to change the scenes of the group; it runs the scene hooks of every plugin for each scene, so a plugin with slow hooks can cause this: %w", formatElapsed(laneGroupWriteTimeout), slow)
		}
		warnLog("Stash was slow to change the scenes of a group; checking what it changed")
	}
}

// fillLaneGroupPass returns the scenes it edited and the last write that
// timed out.
func fillLaneGroupPass(base string, headers map[string]string, groupID string, sceneIDs []string) (int, error, error) {
	changed := 0
	var slow error
	write := func(query string, input jVal, count int) error {
		_, err := graphqlWrite(base, headers, query, jvObj(jvKey("input", input)), laneGroupWriteTimeout)
		if isRequestTimeout(err) {
			slow = err
			return nil
		}
		if err == nil {
			changed += count
		}
		return err
	}
	data, err := graphqlQuery(base, headers, laneGroupMembersQuery, jvObj(jvKey("groups", jvArr(jvStr(groupID)))))
	if err != nil {
		return 0, nil, err
	}
	position := make(map[string]int64, len(sceneIDs))
	for i, id := range sceneIDs {
		position[id] = int64(i + 1)
	}
	var leaving []jVal
	for _, scene := range data.get("findScenes").get("scenes").arr {
		if id := scene.get("id").asString(); position[id] == 0 {
			leaving = append(leaving, jvStr(id))
		}
	}
	for start := 0; start < len(leaving); start += laneGroupsBatch {
		ids := jvArr(leaving[start:min(start+laneGroupsBatch, len(leaving))]...)
		if err := write(removeLaneGroupScenesQuery, jvObj(
			jvKey("ids", ids),
			jvKey("group_ids", jvObj(jvKey("ids", jvArr(jvStr(groupID))), jvKey("mode", jvStr("REMOVE")))),
		), len(ids.arr)); err != nil {
			return changed, slow, err
		}
	}
	for start := 0; start < len(sceneIDs); start += laneGroupsBatch {
		ids := jvArr()
		for _, id := range sceneIDs[start:min(start+laneGroupsBatch, len(sceneIDs))] {
			number, err := pythonIntErr(jvStr(id))
			if err != nil {
				return changed, slow, err
			}
			ids.arr = append(ids.arr, jvInt(number))
		}
		// Read right before writing: the write replaces a scene's whole list.
		data, err := graphqlQuery(base, headers, sceneGroupsQuery, jvObj(jvKey("ids", ids)))
		if err != nil {
			return changed, slow, err
		}
		updates := jvArr()
		for _, scene := range data.get("findScenes").get("scenes").arr {
			id := scene.get("id").asString()
			groups, placed := jvArr(), false
			for _, entry := range scene.get("groups").arr {
				other := entry.get("group").get("id").asString()
				if other != groupID {
					groups.arr = append(groups.arr, jvObj(jvKey("group_id", jvStr(other)), jvKey("scene_index", entry.get("scene_index"))))
				} else if index := entry.get("scene_index"); index.kind != jNull && pythonInt(index) == position[id] {
					placed = true
				}
			}
			if placed {
				continue
			}
			groups.arr = append(groups.arr, jvObj(jvKey("group_id", jvStr(groupID)), jvKey("scene_index", jvInt(position[id]))))
			updates.arr = append(updates.arr, jvObj(jvKey("id", jvStr(id)), jvKey("groups", groups)))
		}
		if len(updates.arr) == 0 {
			continue
		}
		if err := write(setSceneGroupsQuery, updates, len(updates.arr)); err != nil {
			return changed, slow, err
		}
	}
	return changed, slow, nil
}
