package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubSceneGroup struct {
	Group struct {
		ID string `json:"id"`
	} `json:"group"`
	Index *int64 `json:"scene_index"`
}

// groupStash is a Stash that only knows groups and which scenes they hold.
type groupStash struct {
	names  map[string]string
	covers map[string]string
	scenes map[string][]stubSceneGroup
	nextID int
	edited []string
	// The next slowWrites writes take effect but answer only after stall,
	// like a Stash busy with other plugins' scene hooks.
	mu         sync.Mutex
	slowWrites int
	stall      time.Duration
	lost       bool // slow writes never land
}

func (s *groupStash) place(scene, group string, index int64) {
	entry := stubSceneGroup{Index: &index}
	entry.Group.ID = group
	s.scenes[scene] = append(s.scenes[scene], entry)
}

// members lists a group's scenes in order.
func (s *groupStash) members(group string) string {
	type member struct {
		id    string
		index int64
	}
	var found []member
	for id, groups := range s.scenes {
		for _, entry := range groups {
			if entry.Group.ID == group {
				found = append(found, member{id, *entry.Index})
			}
		}
	}
	slices.SortFunc(found, func(a, b member) int { return int(a.index - b.index) })
	var out []string
	for _, m := range found {
		out = append(out, fmt.Sprintf("%s@%d", m.id, m.index))
	}
	return strings.Join(out, " ")
}

func (s *groupStash) drop(scene, group string) {
	s.scenes[scene] = slices.DeleteFunc(s.scenes[scene], func(e stubSceneGroup) bool { return e.Group.ID == group })
}

func (s *groupStash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	locked, stall := true, false
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	if r.Method == http.MethodGet {
		cover := strings.TrimPrefix(s.covers[strings.Split(r.URL.Path, "/")[2]], "data:image/jpeg;base64,")
		image, _ := base64.StdEncoding.DecodeString(cover)
		w.Write(image)
		return
	}
	var request struct {
		Query     string
		Variables struct {
			ID     string
			Groups []string
			IDs    []int64
			Input  json.RawMessage
		}
	}
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var one struct {
		ID, Name string
		Cover    string `json:"front_image"`
		IDs      []string
		GroupIDs struct{ IDs []string } `json:"group_ids"`
	}
	json.Unmarshal(request.Variables.Input, &one)
	data := map[string]any{}
	list := func(keep func(id string) bool) {
		scenes := []map[string]any{}
		for id, groups := range s.scenes {
			if keep(id) {
				scenes = append(scenes, map[string]any{"id": id, "groups": groups})
			}
		}
		data["findScenes"] = map[string]any{"scenes": scenes}
	}
	switch query := request.Query; {
	case strings.Contains(query, "findGroup("):
		data["findGroup"] = nil
		if name, ok := s.names[request.Variables.ID]; ok {
			path := "http://elsewhere:1/group/" + request.Variables.ID + "/frontimage?t=1"
			if s.covers[request.Variables.ID] == "" {
				path += "&default=true"
			}
			data["findGroup"] = map[string]string{"id": request.Variables.ID, "name": name, "front_image_path": path}
		}
	case strings.Contains(query, "groupCreate"):
		s.nextID++
		id := fmt.Sprint(s.nextID)
		s.names[id] = one.Name
		data["groupCreate"] = map[string]string{"id": id}
	case strings.Contains(query, "groupUpdate"):
		if one.Name != "" {
			s.names[one.ID] = one.Name
		}
		if one.Cover != "" {
			s.covers[one.ID] = one.Cover
		}
		data["groupUpdate"] = map[string]string{"id": one.ID}
	case strings.Contains(query, "groupDestroy"):
		delete(s.names, one.ID)
		for scene := range s.scenes {
			s.drop(scene, one.ID)
		}
		data["groupDestroy"] = true
	case strings.Contains(query, "CuratorLaneGroupMembers"):
		list(func(id string) bool {
			return slices.ContainsFunc(s.scenes[id], func(e stubSceneGroup) bool { return e.Group.ID == request.Variables.Groups[0] })
		})
	case strings.Contains(query, "CuratorSceneGroups"):
		list(func(id string) bool {
			return slices.ContainsFunc(request.Variables.IDs, func(n int64) bool { return fmt.Sprint(n) == id })
		})
	case strings.Contains(query, "bulkSceneUpdate"):
		if stall = s.slowWrite(); stall && s.lost {
			break
		}
		for _, id := range one.IDs {
			s.drop(id, one.GroupIDs.IDs[0])
			s.edited = append(s.edited, id)
		}
	case strings.Contains(query, "scenesUpdate"):
		var updates []struct {
			ID     string
			Groups []struct {
				GroupID string `json:"group_id"`
				Index   int64  `json:"scene_index"`
			}
		}
		json.Unmarshal(request.Variables.Input, &updates)
		if stall = s.slowWrite(); stall && s.lost {
			break
		}
		for _, update := range updates {
			s.scenes[update.ID] = nil
			for _, group := range update.Groups {
				s.place(update.ID, group.GroupID, group.Index)
			}
			s.edited = append(s.edited, update.ID)
		}
	default:
		http.Error(w, "unexpected query: "+query, http.StatusBadRequest)
		return
	}
	locked = false
	s.mu.Unlock()
	if stall {
		time.Sleep(s.stall)
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (s *groupStash) slowWrite() bool {
	if s.slowWrites == 0 {
		return false
	}
	s.slowWrites--
	return true
}

func laneGroupConfig(size int64, moodName string, lanes ...jVal) jVal {
	tag := jvObj(jvKey("id", jvStr("hockey")), jvKey("name", jvStr("Hockey")))
	moods := jvArr()
	if moodName != "" {
		moods = jvArr(jvObj(jvKey("id", jvStr("m")), jvKey("name", jvStr(moodName)),
			jvKey("excluded_tags", jvArr()), jvKey("included_tags", jvArr(tag))))
	}
	return jvObj(jvKey("lane_groups", jvArr(lanes...)), jvKey("lane_group_size", jvInt(size)), jvKey("moods", moods))
}

func laneGroupItem(lane, mood string) jVal {
	return jvObj(jvKey("lane", jvStr(lane)), jvKey("mood_id", jvStr(mood)))
}

// laneGroupFixture is a model whose For You lane holds the scenes in order,
// with scenes 2 and 4 tagged Hockey, and a Stash with the user's group 1.
func laneGroupFixture(t *testing.T, scenes int) (dbx, *groupStash) {
	t.Helper()
	db, _ := openTempDB(t)
	t.Cleanup(func() { db.Close() })
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`INSERT INTO model_version(model_id, status, feature_version, config_json, created_at_ms) VALUES ('model', 'published', 'features', '{}', 0)`,
		`INSERT INTO model_lane_order_state(model_id, created_at_ms) VALUES ('model', 0)`,
		`INSERT INTO source_tag(tag_id, name, source_hash) VALUES ('hockey', 'Hockey', 'h')`,
	}
	stash := &groupStash{names: map[string]string{"1": "Mine"}, covers: map[string]string{}, nextID: 1, scenes: map[string][]stubSceneGroup{}}
	for i := 1; i <= scenes; i++ {
		statements = append(statements,
			fmt.Sprintf(`INSERT INTO source_scene(scene_id, source_hash) VALUES ('%d', 'h')`, i),
			fmt.Sprintf(`INSERT INTO source_file(file_id, scene_id, source_hash) VALUES ('f%d', '%d', 'h')`, i, i),
			fmt.Sprintf(`INSERT INTO model_scene_score(model_id, scene_id, general_appeal, direct_appeal, direct_confidence, appeal,
current_fit, confidence, metadata_confidence, recovery, components_json) VALUES ('model', '%d', 0, 0, 0, 0, 0, 0, 0, 0, '{}')`, i),
			fmt.Sprintf(`INSERT INTO model_scene_lane(model_id, scene_id, lane, lane_value) VALUES ('model', '%d', 'stretch', %f)`, i, 1-float64(i)/10),
			fmt.Sprintf(`INSERT INTO model_lane_order(model_id, lane, ordering, position, scene_id, source_lane, utility)
VALUES ('model', 'for_you', 'score_first', %d, '%d', 'stretch', %f)`, i, i, 1-float64(i)/10))
		stash.scenes[fmt.Sprint(i)] = nil
	}
	statements = append(statements, `INSERT INTO scene_tag(scene_id, tag_id) VALUES ('2', 'hockey'), ('4', 'hockey')`)
	for _, query := range statements {
		if _, err := db.Exec(query); err != nil {
			t.Fatalf("%v\n%s", err, query)
		}
	}
	return db, stash
}

func TestSyncLaneGroups(t *testing.T) {
	db, stash := laneGroupFixture(t, 4)
	stash.place("1", "1", 9)
	server := httptest.NewServer(stash)
	defer server.Close()
	sync := func(config jVal) int {
		t.Helper()
		stash.edited = nil
		changed, err := syncLaneGroups(db, server.URL, nil, config)
		if err != nil {
			t.Fatal(err)
		}
		if changed != len(stash.edited) {
			t.Fatalf("reported %d edits, made %v", changed, stash.edited)
		}
		return changed
	}
	expect := func(step, group, name, members string) {
		t.Helper()
		if stash.names[group] != name || stash.members(group) != members {
			t.Fatalf("%s: group %s is %q with %q, want %q with %q", step, group, stash.names[group], stash.members(group), name, members)
		}
	}
	plain, moody := laneGroupItem("for_you", ""), laneGroupItem("for_you", "m")

	sync(laneGroupConfig(3, "Hockey", plain, moody))
	expect("created", "2", "Curator: For You", "1@1 2@2 3@3")
	expect("created", "3", "Curator: For You · Hockey", "2@1 4@2")
	expect("the user's group", "1", "Mine", "1@9")
	if !strings.HasPrefix(stash.covers["2"], "data:image/jpeg;base64,/9j/") || stash.covers["3"] == stash.covers["2"] || stash.covers["1"] != "" {
		t.Fatal("the groups did not get covers of their own")
	}
	stash.covers["2"] = "chosen by the user"
	if changed := sync(laneGroupConfig(3, "Hockey", plain, moody)); changed != 0 {
		t.Fatalf("an unchanged lane edited %d scenes", changed)
	}
	if stash.covers["2"] != "chosen by the user" {
		t.Fatal("the user's cover was replaced")
	}
	hockeyCover := stash.covers["3"]
	// Best pick leaves: only what moved is edited.
	if _, err := db.Exec(`UPDATE source_file SET available=0 WHERE scene_id='1'`); err != nil {
		t.Fatal(err)
	}
	sync(laneGroupConfig(3, "Ice", plain, moody))
	expect("after a scene left", "2", "Curator: For You", "2@1 3@2 4@3")
	expect("after the mood was renamed", "3", "Curator: For You · Ice", "2@1 4@2")
	if ice, err := laneCover("for_you", "Ice"); err != nil || stash.covers["3"] == hockeyCover ||
		stash.covers["3"] != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(ice) {
		t.Fatalf("the cover still shows the mood's old name (%v)", err)
	}
	expect("the user's group", "1", "Mine", "1@9")
	// A renamed group is the user's; Curator makes a new one.
	stash.names["2"] = "Keep this"
	sync(laneGroupConfig(2, "Ice", plain, moody))
	expect("renamed by the user", "2", "Keep this", "2@1 3@2 4@3")
	expect("its replacement", "4", "Curator: For You", "2@1 3@2")
	// Deleting the mood drops its group instead of mirroring the bare lane.
	sync(laneGroupConfig(2, "", plain, moody))
	if _, ok := stash.names["3"]; ok {
		t.Fatal("the deleted mood's group is still there")
	}
	// Turning everything off leaves only what isn't Curator's.
	sync(laneGroupConfig(2, ""))
	if len(stash.names) != 2 || stash.names["1"] != "Mine" || stash.names["2"] != "Keep this" {
		t.Fatalf("groups left: %v", stash.names)
	}
	if stored, err := storedLaneGroups(db); err != nil || len(stored) != 0 {
		t.Fatalf("records left: %v %v", stored, err)
	}
}

func TestEveryLaneHasACoverAndLabel(t *testing.T) {
	for lane := range slateLanes {
		if _, err := laneCover(lane, "Mood"); err != nil || laneLabels[lane] == "" {
			t.Errorf("%s: label %q, %v", lane, laneLabels[lane], err)
		}
	}
}

func TestLaneCoverMoodNames(t *testing.T) {
	plain, err := laneCover("revisit", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, drawn := range map[string]bool{"Hockey": true, "Älskling Привет": true, strings.Repeat("Long name ", 8): true, "🏒": false, "冰球": false} {
		cover, err := laneCover("revisit", name)
		if err != nil || bytes.Equal(cover, plain) == drawn {
			t.Errorf("%q: drawn %v, want %v (%v)", name, !drawn, drawn, err)
		}
	}
}

func TestLaneGroupSettingsAndSchedule(t *testing.T) {
	for name, values := range map[string]jVal{
		"unknown lane": jvObj(jvKey("lane_groups", jvArr(laneGroupItem("nope", "")))),
		"duplicate":    jvObj(jvKey("lane_groups", jvArr(laneGroupItem("revisit", ""), laneGroupItem("revisit", "")))),
		"no mood_id":   jvObj(jvKey("lane_groups", jvArr(jvObj(jvKey("lane", jvStr("revisit")))))),
		"too many":     jvObj(jvKey("lane_group_size", jvInt(201))),
	} {
		if err := validateConfig(values); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	db, _ := openTempDB(t)
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	queued := func() int64 {
		return scanInt(db, `SELECT count(*) FROM curator_job WHERE job_type=? AND state='queued'`, laneGroupsTask)
	}
	enqueueLaneGroups(db, jvObj())
	if queued() != 0 {
		t.Fatal("a sync was queued with no lanes picked")
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json=?`, laneGroupConfig(50, "", laneGroupItem("revisit", "")).marshalCompact()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO curator_job(job_id, job_type, state, started_at_ms, finished_at_ms) VALUES ('j', ?, 'complete', 1, ?)`, laneGroupsTask, nowMs()-1000); err != nil {
		t.Fatal(err)
	}
	enqueueLaneGroups(db, jvObj())
	if queued() != 0 {
		t.Fatal("a sync was queued right after the last one")
	}
	if _, err := db.Exec(`UPDATE curator_job SET finished_at_ms=? WHERE job_id='j'`, nowMs()-laneGroupsIntervalMs-1000); err != nil {
		t.Fatal(err)
	}
	enqueueLaneGroups(db, jvObj())
	if queued() != 1 {
		t.Fatal("no sync was queued after a model update")
	}
}

func TestSlowStashGroupWritesCarryOn(t *testing.T) {
	db, stash := laneGroupFixture(t, 25)
	server := httptest.NewServer(stash)
	defer server.Close()
	previous := laneGroupWriteTimeout
	laneGroupWriteTimeout = 50 * time.Millisecond
	defer func() { laneGroupWriteTimeout = previous }()
	stash.stall = 200 * time.Millisecond
	plain, moody := laneGroupItem("for_you", ""), laneGroupItem("for_you", "m")
	want := func(n int) string {
		var out []string
		for i := 1; i <= n; i++ {
			out = append(out, fmt.Sprintf("%d@%d", i, i))
		}
		return strings.Join(out, " ")
	}

	// Writes that time out still land; the sync goes on and checks.
	stash.slowWrites = 2
	if _, err := syncLaneGroups(db, server.URL, nil, laneGroupConfig(25, "Hockey", plain, moody)); err != nil {
		t.Fatal(err)
	}
	if got := stash.members("2"); got != want(25) {
		t.Fatalf("group holds %q", got)
	}
	if got := stash.members("3"); got != "2@1 4@2" {
		t.Fatalf("mood group holds %q", got)
	}
	// Small batches: 25 scenes take three writes.
	stash.edited = nil
	stash.slowWrites = 0
	if _, err := db.Exec(`UPDATE source_file SET available=0 WHERE scene_id='1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := syncLaneGroups(db, server.URL, nil, laneGroupConfig(25, "Hockey", plain, moody)); err != nil {
		t.Fatal(err)
	}
	if len(stash.edited) != 25 {
		t.Fatalf("edited %d scenes, want 1 removed and 24 renumbered", len(stash.edited))
	}

	// A Stash that never gets the writes done fails the sync, but every
	// group still gets its turn.
	if _, err := db.Exec(`UPDATE source_file SET available=1 WHERE scene_id='1'`); err != nil {
		t.Fatal(err)
	}
	stash.slowWrites, stash.lost = 1000, true
	_, err := syncLaneGroups(db, server.URL, nil, laneGroupConfig(25, "Hockey", plain, moody))
	if !isRequestTimeout(err) || !strings.HasPrefix(err.Error(), "Curator: For You: Stash took longer") {
		t.Fatalf("got %v, want a timeout naming the group", err)
	}
	stash.slowWrites, stash.lost = 0, false
	if _, err := syncLaneGroups(db, server.URL, nil, laneGroupConfig(25, "Hockey", plain, moody)); err != nil {
		t.Fatal(err)
	}
	if got := stash.members("2"); got != want(25) {
		t.Fatalf("group holds %q", got)
	}
}
