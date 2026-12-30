// The Alcova plugin: the same model behind Alcova's "For you" page.
//
// Alcova starts the program named curator-alcova with an empty environment and
// talks JSON lines with it, one job at a time (its docs/v1/plugin-media.md and
// plugin-recommendations.md and plugin-pages.md). A job names a small SQLite copy of what one
// person sees and did, a folder to keep this person's sidecar in, and a folder
// for the result. The build runs in a child process: its memory is gone when it
// ends, and a cancel ends it at once.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const (
	alcovaProgram   = "curator-alcova"
	alcovaBuildMode = "alcova-build"
	alcovaMostPicks = 500
	alcovaFormat    = 1
	alcovaHash      = "alcova"
)

// buildMaps is off for builds that never show the taste and performer maps:
// they take more than half of a full build.
var buildMaps = true

// storeEveryReason is off for builds that show only the first scenes of each
// list: what a score is made of is then stored for those alone
// (reasonsPerList), not for the whole library.
var storeEveryReason = true

// reasonsPerList leaves room for scenes that drop out of a list later.
const reasonsPerList = 2 * alcovaMostPicks

type alcovaInput struct {
	Kind    string `json:"kind"`
	Library string `json:"library"`
	Store   string `json:"store"`
	Out     string `json:"out"`
	At      int64  `json:"at"`
}

type alcovaMessage struct {
	Type     string         `json:"type"`
	Job      string         `json:"job"`
	Input    alcovaInput    `json:"input"`
	Settings map[string]any `json:"settings"`
}

func isAlcovaProgram(name string) bool {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(name)), ".exe") == alcovaProgram
}

// runAlcova answers jobs until its input ends.
func runAlcova(in io.Reader, say func(map[string]any)) {
	say(map[string]any{"type": "ready", "protocol": 1})
	lines := make(chan alcovaMessage)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			var message alcovaMessage
			if json.Unmarshal(scanner.Bytes(), &message) == nil {
				lines <- message
			}
		}
	}()
	for message := range lines {
		if message.Type != "start" {
			continue
		}
		if message.Input.Kind != "recommendations" {
			say(map[string]any{"type": "error", "job": message.Job, "message": "Curator only makes lists of scenes"})
			continue
		}
		if !alcovaJob(message, lines, say) {
			return
		}
	}
}

// alcovaJob runs one build in a child process. False means the input ended.
func alcovaJob(job alcovaMessage, lines <-chan alcovaMessage, say func(map[string]any)) bool {
	answer := func(kind string, more map[string]any) {
		out := map[string]any{"type": kind, "job": job.Job}
		for key, value := range more {
			out[key] = value
		}
		say(out)
	}
	failed := func(err error) { answer("error", map[string]any{"message": err.Error()}) }
	program, err := os.Executable()
	if err != nil {
		failed(err)
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	child := exec.CommandContext(ctx, program, alcovaBuildMode)
	child.WaitDelay = 5 * time.Second
	memory := 2048
	if value, ok := job.Settings["memory_mb"].(float64); ok && value >= 512 {
		memory = int(value)
	}
	child.Env = append(os.Environ(), fmt.Sprintf("GOMEMLIMIT=%dMiB", memory), "SQLITE_TMPDIR="+job.Input.Out)
	if value, ok := job.Settings["threads"].(float64); ok && value >= 1 {
		child.Env = append(child.Env, "GOMAXPROCS="+strconv.Itoa(int(value)))
	}
	payload, err := json.Marshal(job.Input)
	if err != nil {
		failed(err)
		return true
	}
	// The child stops, with whatever it started, when this closes: on a cancel,
	// and also when this program is gone.
	hold, err := child.StdinPipe()
	if err != nil {
		failed(err)
		return true
	}
	defer hold.Close()
	child.Stderr = os.Stderr
	output, err := child.StdoutPipe()
	if err != nil {
		failed(err)
		return true
	}
	if err := child.Start(); err != nil {
		failed(err)
		return true
	}
	if _, err := hold.Write(append(payload, '\n')); err != nil {
		cancel()
	}
	type step struct {
		Progress float64 `json:"progress"`
		Error    string  `json:"error"`
	}
	steps := make(chan step)
	go func() {
		defer close(steps)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			var value step
			if json.Unmarshal(scanner.Bytes(), &value) == nil {
				steps <- value
			}
		}
	}()
	// Alcova takes a minute of silence for a hang, and some steps are longer.
	beat := time.NewTicker(5 * time.Second)
	defer beat.Stop()
	done, problem, told := 0.0, "", time.Time{}
	stopped, open := false, true
	for steps != nil {
		select {
		case value, more := <-steps:
			if !more {
				steps = nil
				break
			}
			if value.Error != "" {
				problem = value.Error
			}
			done = max(done, value.Progress)
			if !stopped && time.Since(told) >= time.Second {
				told = time.Now()
				answer("progress", map[string]any{"done": done})
			}
		case <-beat.C:
			if !stopped {
				answer("progress", map[string]any{"done": done})
			}
		case message, more := <-lines:
			if !more {
				open, lines = false, nil
				stopped = true
				hold.Close()
			} else if message.Type == "cancel" && message.Job == job.Job {
				stopped = true
				hold.Close()
			}
		}
	}
	err = child.Wait()
	switch {
	case stopped:
		answer("cancelled", nil)
	case problem != "":
		answer("error", map[string]any{"message": problem})
	case err != nil:
		failed(fmt.Errorf("the build stopped: %v", err))
	default:
		answer("result", map[string]any{"file": "lists.json"})
	}
	return open
}

// runAlcovaBuild is the child: one build, from the job on stdin.
func runAlcovaBuild() {
	ownGroup()
	lowerWorkerPriority()
	buildMaps = false
	storeEveryReason = false
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(workerGCPercent) // as the daemon does
	}
	var input alcovaInput
	in := bufio.NewReader(os.Stdin)
	line, err := in.ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, &input)
	}
	if err == nil {
		go func() {
			_, _ = io.Copy(io.Discard, in)
			endGroup()
			os.Exit(3)
		}()
		err = alcovaBuild(input, func(fraction float64) {
			_ = writeJSONLine(map[string]any{"progress": fraction})
		})
	}
	if err != nil {
		_ = writeJSONLine(map[string]any{"error": err.Error()})
		os.Exit(1)
	}
}

func alcovaBuild(input alcovaInput, tell func(float64)) error {
	// Some stages count from the start again.
	reached := 0.0
	report := func(fraction float64) {
		reached = max(reached, min(fraction, 1))
		tell(reached)
	}
	now := input.At * 1000
	db, err := openDatabase(filepath.Join(input.Store, "curator.sqlite3"), false, nil)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := migrate(db, now); err != nil {
		return err
	}
	report(0.01)
	tags, brought, err := alcovaFill(db, input.Library, input.Store)
	if err != nil {
		return fmt.Errorf("reading the library: %v", err)
	}
	if err := alcovaTaxonomy(db, tags, now); err != nil {
		return fmt.Errorf("reading the tag categories: %v", err)
	}
	report(0.05)
	span := func(from, to float64) func(int, int) {
		return func(processed, total int) { report(from + (to-from)*float64(processed)/float64(max(1, total))) }
	}
	if _, err := historicalRebuild(db, nil, span(0.05, 0.1)); err != nil {
		return err
	}
	if err := attachActiveArtifacts(db); err != nil {
		return err
	}
	built, err := modelBuild(db, now, span(0.1, 0.95))
	if err != nil {
		return err
	}
	edition, err := alcovaEdition(db, built.modelID)
	if err != nil {
		return fmt.Errorf("making the lists: %v", err)
	}
	result := alcovaMap{"lanes": edition["lanes"]}
	if brought != nil {
		result["brought"] = brought
	}
	// The lists are what matters most, so they come even when this doesn't.
	if page, err := alcovaInsights(db); err == nil {
		result["pages"] = []alcovaMap{page}
	} else {
		fmt.Fprintln(os.Stderr, "Insights couldn't be made:", err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(input.Out, "lists.json"), text, 0o600); err != nil {
		return err
	}
	if err := pruneSnapshots(db); err != nil {
		return err
	}
	// The taxonomies before this one are of no use.
	if _, err := db.Exec(`DELETE FROM taxonomy_snapshot WHERE snapshot_id IS NOT
(SELECT value FROM application_meta WHERE key='taxonomy_snapshot_id')`); err != nil {
		return err
	}
	report(1)
	return nil
}

// alcovaTable copies one kind of thing: what is gone goes, the rest is
// inserted or updated, so rows that point at it stay.
type alcovaTable struct{ table, key, columns, query string }

var alcovaTables = []alcovaTable{
	{"source_studio", "studio_id", "studio_id, name, parent_studio_id, favorite, rating100, source_hash",
		`SELECT CAST(id AS TEXT), name, CAST(parent_id AS TEXT), favorite, rating, '` + alcovaHash + `' FROM lib.studios`},
	{"source_tag", "tag_id", "tag_id, name, source_hash",
		`SELECT CAST(id AS TEXT), name, '` + alcovaHash + `' FROM lib.tags`},
	{"source_performer", "performer_id", `performer_id, name, favorite, birthdate, ethnicity, country, eye_color, hair_color,
height_cm, weight_kg, measurements, augmentation, tattoos, piercings, gender, rating100, source_hash`,
		`SELECT CAST(id AS TEXT), name, favorite, birthdate, ethnicity, country, eye_color, hair_color,
height_cm, weight_kg, measurements, breast_type, tattoos, piercings, gender, rating, '` + alcovaHash + `' FROM lib.performers`},
	// A favourite scene without a rating counts as one rated highest.
	{"source_scene", "scene_id", `scene_id, title, details, scene_date, studio_id, play_count, play_duration_seconds,
rating100, created_at_ms, organized, source_hash`,
		`SELECT CAST(s.id AS TEXT), s.title, s.details, s.date, CAST(s.studio_id AS TEXT), coalesce(p.n, 0), max(0, coalesce(s.watched, 0)),
coalesce(s.rating, CASE WHEN s.favorite THEN 100 END), s.created_at * 1000, s.organized, '` + alcovaHash + `'
FROM lib.scenes s LEFT JOIN (SELECT scene_id, count(*) n FROM lib.history WHERE what='play' GROUP BY scene_id) p ON p.scene_id=s.id`},
}

// alcovaRows is a table whose rows come from the copy as they are. rest holds
// the columns outside the key.
type alcovaRows struct{ table, key, rest, query string }

// alcovaCopied are brought in line row by row, in this order: a library has
// hundreds of thousands of these, and few change between two builds.
var alcovaCopied = []alcovaRows{
	{"tag_parent", "tag_id, parent_tag_id", "", `SELECT DISTINCT CAST(tag_id AS TEXT), CAST(parent_id AS TEXT) FROM lib.tag_parents WHERE tag_id<>parent_id`},
	{"source_tag_stash_id", "tag_id, endpoint", "stash_id", `SELECT CAST(tag_id AS TEXT), service, min(id) FROM lib.tag_ids GROUP BY tag_id, service`},
	{"source_file", "file_id", "scene_id, duration_seconds, available, width, height, bit_rate, source_hash",
		`SELECT CAST(id AS TEXT), CAST(id AS TEXT), CAST(duration AS REAL), 1, width, height, bit_rate, '` + alcovaHash + `' FROM lib.scenes WHERE playable`},
	{"scene_performer", "scene_id, performer_id", "position",
		`SELECT CAST(scene_id AS TEXT), CAST(performer_id AS TEXT), row_number() OVER (PARTITION BY scene_id ORDER BY performer_id) - 1 FROM lib.scene_performers`},
	{"scene_marker", "marker_id", "scene_id, seconds, end_seconds, primary_tag_id, source_hash",
		`SELECT CAST(id AS TEXT), CAST(scene_id AS TEXT), max(0.0, seconds), CAST(end_seconds AS REAL), CAST(tag_id AS TEXT), '` + alcovaHash + `' FROM lib.moments WHERE tag_id IS NOT NULL`},
	{"marker_tag", "marker_id, tag_id", "", `SELECT DISTINCT CAST(moment_id AS TEXT), CAST(tag_id AS TEXT) FROM lib.moment_tags WHERE moment_id IN (SELECT id FROM lib.moments WHERE tag_id IS NOT NULL)`},
	{"source_play", "scene_id, played_at_ms, ordinal", "",
		`SELECT CAST(scene_id AS TEXT), at * 1000, row_number() OVER (PARTITION BY scene_id ORDER BY at) - 1 FROM lib.history WHERE what='play' AND at>=0`},
	{"source_o", "scene_id, occurred_at_ms, ordinal", "",
		`SELECT CAST(scene_id AS TEXT), at * 1000, row_number() OVER (PARTITION BY scene_id ORDER BY at) - 1 FROM lib.history WHERE what='o' AND at>=0`},
}

// alcovaCopy brings one table in line, writing only the rows that differ.
func alcovaCopy(run func(string) error, t alcovaRows) error {
	columns := t.key
	if t.rest != "" {
		columns += ", " + t.rest
	}
	// EXCEPT counts two empty values as the same, which NOT IN doesn't.
	if err := run(fmt.Sprintf(`DELETE FROM %[1]s WHERE (%[2]s) IN (SELECT %[2]s FROM (SELECT %[3]s FROM %[1]s EXCEPT SELECT * FROM (%[4]s)))`,
		t.table, t.key, columns, t.query)); err != nil {
		return err
	}
	return run(fmt.Sprintf(`INSERT INTO %s(%s) SELECT * FROM (%s) WHERE 1 ON CONFLICT DO NOTHING`, t.table, columns, t.query))
}

// alcovaSceneTags does the same for the largest table by far. The copy holds
// each tag of a scene once, so equal counts after adding what is missing mean
// that nothing is left over, and the slower look for rows to take away can wait.
func alcovaSceneTags(run func(string) error, count func(string) (int64, error)) error {
	if err := run(`INSERT INTO scene_tag(scene_id, tag_id, provenance)
SELECT CAST(l.scene_id AS TEXT), CAST(l.tag_id AS TEXT), 'scene' FROM lib.scene_tags l
WHERE NOT EXISTS (SELECT 1 FROM scene_tag s WHERE s.scene_id=CAST(l.scene_id AS TEXT) AND s.tag_id=CAST(l.tag_id AS TEXT) AND s.provenance='scene')`); err != nil {
		return err
	}
	have, err := count(`SELECT count(*) FROM scene_tag`)
	if err != nil {
		return err
	}
	want, err := count(`SELECT count(*) FROM lib.scene_tags`)
	if err != nil || have == want {
		return err
	}
	return run(`DELETE FROM scene_tag WHERE (scene_id, tag_id, provenance) IN (SELECT scene_id, tag_id, provenance FROM scene_tag
EXCEPT SELECT CAST(scene_id AS TEXT), CAST(tag_id AS TEXT), 'scene' FROM lib.scene_tags)`)
}

// alcovaTastes are written anew each time: a few hundred rows, which the
// answers brought from a Curator in Stash add to.
var alcovaTastes = []string{
	`DELETE FROM direct_tag_preference`,
	`DELETE FROM direct_tag_preference_history`,
	// What one says of a tag in Alcova, on Curator's seven steps. A rating says more than a heart.
	`INSERT INTO direct_tag_preference_history(preference_id, tag_id, value, occurred_at_ms)
SELECT 'alcova-' || id, CAST(id AS TEXT), CASE WHEN rating IS NULL THEN 0.75 WHEN rating>=90 THEN 1 WHEN rating>=75 THEN 0.75 WHEN rating>=60 THEN 0.5
WHEN rating>40 THEN 0 WHEN rating>25 THEN -0.5 WHEN rating>10 THEN -0.75 ELSE -1 END, 0 FROM lib.tags WHERE favorite OR rating IS NOT NULL`,
	`INSERT INTO direct_tag_preference(tag_id, preference_id, value, occurred_at_ms)
SELECT tag_id, preference_id, value, occurred_at_ms FROM direct_tag_preference_history`,
}

// alcovaFill brings the sidecar's source tables in line with the copy.
func alcovaFill(db dbx, library, store string) ([]taxonomyRow, alcovaMap, error) {
	if _, err := db.Exec(`ATTACH DATABASE ? AS lib`, fileURI(library, true)); err != nil {
		return nil, nil, err
	}
	defer db.Exec(`DETACH DATABASE lib`)
	var brought alcovaMap
	var format int
	if err := db.QueryRow(`SELECT format FROM lib.about`).Scan(&format); err != nil {
		return nil, nil, err
	}
	if format != alcovaFormat {
		return nil, nil, fmt.Errorf("Alcova's copy has format %d, and this version of Curator reads %d", format, alcovaFormat)
	}
	err := withTxn(db, func(conn *sql.Conn) error {
		ctx := context.Background()
		run := func(query string) error {
			_, err := conn.ExecContext(ctx, query)
			return err
		}
		// A studio may come before the one above it.
		if err := run(`PRAGMA defer_foreign_keys = ON`); err != nil {
			return err
		}
		for _, t := range alcovaTables {
			var updates, now, then []string
			for _, column := range strings.Split(t.columns, ",") {
				column = strings.TrimSpace(column)
				if column != t.key {
					updates = append(updates, column+"=excluded."+column)
					now, then = append(now, t.table+"."+column), append(then, "excluded."+column)
				}
			}
			if err := run(fmt.Sprintf(`INSERT INTO %s(%s) SELECT * FROM (%s) WHERE 1 ON CONFLICT(%s) DO UPDATE SET %s WHERE (%s) IS NOT (%s)`,
				t.table, t.columns, t.query, t.key, strings.Join(updates, ", "), strings.Join(now, ", "), strings.Join(then, ", "))); err != nil {
				return fmt.Errorf("%s: %v", t.table, err)
			}
		}
		for i := len(alcovaTables) - 1; i >= 0; i-- {
			t := alcovaTables[i]
			source := map[string]string{"source_studio": "studios", "source_tag": "tags", "source_performer": "performers", "source_scene": "scenes"}[t.table]
			if err := run(fmt.Sprintf(`DELETE FROM %s WHERE %s NOT IN (SELECT CAST(id AS TEXT) FROM lib.%s)`, t.table, t.key, source)); err != nil {
				return fmt.Errorf("%s: %v", t.table, err)
			}
		}
		for _, t := range alcovaCopied {
			if err := alcovaCopy(run, t); err != nil {
				return fmt.Errorf("%s: %v", t.table, err)
			}
		}
		if err := alcovaSceneTags(run, func(query string) (n int64, err error) {
			err = conn.QueryRowContext(ctx, query).Scan(&n)
			return n, err
		}); err != nil {
			return fmt.Errorf("scene_tag: %v", err)
		}
		for _, query := range alcovaTastes {
			if err := run(query); err != nil {
				return fmt.Errorf("tag tastes: %v", err)
			}
		}
		used, missing, err := answersBring(conn, store)
		if used+missing > 0 {
			brought = alcovaMap{"used": used, "missing": missing}
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.Query(`SELECT coalesce((SELECT min(x.id) FROM lib.tag_ids x WHERE x.tag_id=t.id AND x.service=t.category_service), 'local-' || t.id),
t.name, t.category_id, t.category, coalesce(t.category_group, '') FROM lib.tags t WHERE t.category_service=? AND t.category_id IS NOT NULL AND t.name IS NOT NULL ORDER BY t.id`, defaultStashDBEndpoint)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var tags []taxonomyRow
	for rows.Next() {
		var row taxonomyRow
		if err := rows.Scan(&row.id, &row.name, &row.categoryID, &row.category, &row.group); err != nil {
			return nil, nil, err
		}
		tags = append(tags, row)
	}
	return tags, brought, rows.Err()
}

type taxonomyRow struct{ id, name, categoryID, category, group string }

const defaultStashDBEndpoint = "https://stashdb.org/graphql"

// alcovaTaxonomy uses the StashDB categories Alcova has for its tags already,
// so nothing is asked of StashDB.
func alcovaTaxonomy(db dbx, rows []taxonomyRow, now int64) error {
	if len(rows) == 0 {
		return nil
	}
	var categories []taxonomyCategory
	var tags []taxonomyTag
	had, known := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if !known[row.categoryID] {
			known[row.categoryID] = true
			categories = append(categories, taxonomyCategory{categoryID: row.categoryID, name: row.category, group: row.group})
		}
		if !had[row.id] {
			had[row.id] = true
			tags = append(tags, taxonomyTag{tagID: row.id, name: row.name, aliases: []string{}, categoryID: row.categoryID})
		}
	}
	_, _, err := taxonomyStorePublish(db, defaultStashDBEndpoint, categories, tags, now)
	return err
}

type alcovaReason struct {
	Why string `json:"why"`
	ID  int64  `json:"id"`
}
type alcovaPick struct {
	ID      int64          `json:"id"`
	Reasons []alcovaReason `json:"reasons"`
}
type alcovaLane struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	About  string       `json:"about"`
	Scenes []alcovaPick `json:"scenes"`
}

var alcovaLanes = [][3]string{
	{"for_you", "For you", "A mix of strong matches, scenes worth another look, and a little discovery."},
	{"best_bets", "Best bets", "The strongest matches you haven't watched, for a dependable choice now."},
	{"new_arrivals", "New arrivals", "Your best matches among the scenes added most recently."},
	{"revisit", "Revisit", "Scenes you enjoyed before, brought back after enough time away."},
	{"stretch", "Stretch", "Mostly your taste, with one thing different."},
	{"blind_spots", "Blind spots", "Studios and tags you barely watch, though there are signs you may like them."},
	{"dormant", "Dormant", "Performers, studios and tags you used to watch a lot."},
}

func alcovaEdition(db dbx, modelID string) (map[string][]alcovaLane, error) {
	edition := make([]alcovaLane, 0, len(alcovaLanes))
	wanted := map[string]bool{}
	orders := make([][]*recommendationItem, len(alcovaLanes))
	for i, lane := range alcovaLanes {
		entries, err := laneSceneOrder(db, modelID, lane[0], true)
		if err != nil {
			return nil, err
		}
		orders[i] = entries[:min(alcovaMostPicks, len(entries))]
		for _, entry := range orders[i] {
			wanted[entry.sceneID] = true
		}
	}
	reasons, err := deriveReasons(db, modelID, wanted)
	if err != nil {
		return nil, err
	}
	for i, lane := range alcovaLanes {
		scenes := make([]alcovaPick, 0, len(orders[i]))
		had := map[string]bool{}
		for _, entry := range orders[i] {
			id, err := strconv.ParseInt(entry.sceneID, 10, 64)
			if err != nil || had[entry.sceneID] {
				continue
			}
			had[entry.sceneID] = true
			scenes = append(scenes, alcovaPick{ID: id, Reasons: alcovaReasons(id, reasons[entry.sceneID])})
		}
		edition = append(edition, alcovaLane{ID: strings.ReplaceAll(lane[0], "_", "-"), Name: lane[1], About: lane[2], Scenes: scenes})
	}
	return map[string][]alcovaLane{"lanes": edition}, nil
}

// alcovaReasons are the reasons for a scene that name something, strongest
// first. Alcova writes the sentences.
func alcovaReasons(scene int64, all []*explanationReason) []alcovaReason {
	out := []alcovaReason{}
	add := func(why, id string) {
		number, err := strconv.ParseInt(id, 10, 64)
		if err != nil || len(out) >= 5 {
			return
		}
		for _, had := range out {
			if had.Why == why && had.ID == number {
				return
			}
		}
		out = append(out, alcovaReason{why, number})
	}
	for _, r := range all {
		if r.direction != "positive" {
			continue
		}
		switch r.code {
		case "direct.positive":
			add("liked_before", strconv.FormatInt(scene, 10))
		case "appeal.performer_identity":
			add("performer", r.subjectID.asString())
		case "appeal.performer_similar":
			if matches := r.detail.get("matches"); len(matches.arr) > 0 {
				add("like_performer", matches.arr[0].get("performer_id").asString())
			}
		case "appeal.studio":
			add("studio", r.subjectID.asString())
		case "appeal.tag_positive", "appeal.tag_declared_positive":
			add("tag", r.subjectID.asString())
		case "appeal.content_neighbor":
			add("like_scene", r.subjectID.asString())
		}
	}
	return out
}
