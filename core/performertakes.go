package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Performer notes: a plain bio written from the library, "Did you know" facts
// picked from her ThePornDB biography (opt-in, see performerfacts.go), and
// scenes of hers to open. The bio and the picking are done by Qwen3 4B after
// the hooks and scene takes, in the same job. The tables and operations keep
// the name they started with: performer takes.
const (
	performerTakeWriter = "qwen3-4b-2507-q4km/performer-v4"
	// performerTakeContext: tokens of context; a long biography runs to ~1,200.
	performerTakeContext = 4096
	// performerTakeLadder: the ladder's top performers get notes unasked.
	performerTakeLadder = 50
	// performerTakePerRun caps one job: each performer takes a minute or two
	// on a small CPU, and the job comes back for the rest.
	performerTakePerRun = 10
	performerTakeTries  = 2
	performerBioTokens  = 200
	// performerTakeRewriteMs: changed notes wait this long since they were
	// written before they are rewritten unasked.
	performerTakeRewriteMs = 14 * 24 * 3600 * 1000
	// performerTakeMinFree: the model needs ~3.1 GB while writing.
	performerTakeMinFree = 3_500_000_000
	// performerTakeScenes: her most played scenes shown with her notes.
	performerTakeScenes = 3
	// performerTakeMinDetails: a scene with a shorter description says too
	// little to be worth showing.
	performerTakeMinDetails = 80
)

// performerTakeModel: Qwen3 4B Instruct 2507, Q4_K_M, as published by
// unsloth (pinned revision; Apache 2.0). The checksum is what counts.
var performerTakeModel = mlFile{
	name:   "Qwen3-4B-Instruct-2507-Q4_K_M.gguf",
	urls:   []string{"https://huggingface.co/unsloth/Qwen3-4B-Instruct-2507-GGUF/resolve/a06e946bb6b655725eafa393f4a9745d460374c9/Qwen3-4B-Instruct-2507-Q4_K_M.gguf"},
	sha256: "3605803b982cb64aead44f6c1b2ae36e3acdb41d8e46c8a94c6533bc4c67e597",
	size:   2497281120,
}

func init() {
	if override := os.Getenv("CURATOR_PERFORMER_MODEL_URL"); override != "" {
		performerTakeModel.urls = []string{override}
	}
}

const performerBioVoice = `Write a neutral performer bio for a media library's performer page: 3 sentences, third person, factual, no praise or opinion. Use only the facts given.

Example, for a made-up performer:
"Mara Vale has been active since 2015. She is a red-haired performer, 178 cm tall, with a sleeve tattoo on her left arm. Her scenes are mostly office and hotel stories for studios such as Office Hours and Late Shift, often with Kaia Rose."`

var (
	// Graphic words: kept out of bios, facts and scene premises.
	performerTakeGraphic = regexp.MustCompile(`(?i)\b(cum\w*|cocks?|dicks?|pussy|fuck\w*|creampie\w*|anal|blow ?jobs?|squirt\w*|deepthroat\w*|gang ?bang\w*|orgasm\w*|facials?|getting laid|coming (all )?over|all over (her|your|his) (face|body|tits))\b`)
	performerTakeRefusal = regexp.MustCompile(`(?i)^(i'm not|i am not|i can't|i cannot|i won't|i will not|sorry|as an ai|unfortunately)`)
	// Tags that call anyone young have no place in a bio.
	performerTakeYoungTag = regexp.MustCompile(`(?i)young|adorable|innocent|barely|\b1[89]\b|college|school`)
	performerTakeSplit    = regexp.MustCompile(`([.!?])\s+`)
	// A bio is about her, not about the user.
	performerBioAboutYou = regexp.MustCompile(`(?i)\b(you|your|played|plays|matchups?|favou?rites?|ladder|rank\w*)\b`)
)

// performerTakeSource is what one performer's notes are written from.
type performerTakeSource struct {
	id, name  string
	themes    string // what her scenes lean on, shown as links
	bioFacts  string
	hash      string // over the stable parts of the facts
	suggestID string // a never-played scene to try next
	career    string // filled in by the task, from Stash
	requested bool

	// Her ThePornDB biography, filled in by the task when facts are on.
	tpdbID, tpdbBio string
	tpdbFailed      bool // couldn't be read this time
}

// performerTakeLibrary holds what every performer's facts read, loaded once.
type performerTakeLibrary struct {
	performers map[string]performerTakeRow
	plays      map[string]int64 // scene_id -> counted plays
	tagShare   map[string]float64
	tagName    map[string]string
	kinds      map[string]tagKindResult
	studioName map[string]string
	sceneCount int
}

type performerTakeRow struct {
	name, gender, hair, eyes, measurements, augmentation, tattoos string
	height                                                        int64
	favorite                                                      bool
}

type performerTakeScene struct {
	id, title, details, date, studio string
	plays                            int64
	order                            string
}

func loadPerformerTakeLibrary(db dbx) (*performerTakeLibrary, error) {
	lib := &performerTakeLibrary{
		performers: map[string]performerTakeRow{}, plays: map[string]int64{},
		tagShare: map[string]float64{}, tagName: map[string]string{}, studioName: map[string]string{},
	}
	rows, err := db.Query(`SELECT performer_id, coalesce(name, ''), coalesce(gender, ''), coalesce(hair_color, ''),
coalesce(eye_color, ''), coalesce(measurements, ''), coalesce(augmentation, ''), coalesce(tattoos, ''),
coalesce(height_cm, 0), coalesce(favorite, 0) FROM source_performer`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var r performerTakeRow
		var favorite int64
		if err := rows.Scan(&id, &r.name, &r.gender, &r.hair, &r.eyes, &r.measurements, &r.augmentation, &r.tattoos, &r.height, &favorite); err != nil {
			rows.Close()
			return nil, err
		}
		r.favorite = favorite != 0
		lib.performers[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := scanPairs(db, `SELECT studio_id, coalesce(name, '') FROM source_studio`, func(id, name string) { lib.studioName[id] = name }); err != nil {
		return nil, err
	}
	if err := scanPairs(db, `SELECT tag_id, coalesce(name, '') FROM source_tag`, func(id, name string) { lib.tagName[id] = name }); err != nil {
		return nil, err
	}
	playRows, err := db.Query(`SELECT scene_id, coalesce(play_count, 0) FROM counted_scene_play`)
	if err != nil {
		return nil, err
	}
	for playRows.Next() {
		var id string
		var n int64
		if err := playRows.Scan(&id, &n); err != nil {
			playRows.Close()
			return nil, err
		}
		lib.plays[id] = n
	}
	playRows.Close()
	if err := playRows.Err(); err != nil {
		return nil, err
	}
	if err := db.QueryRow(`SELECT count(*) FROM source_scene`).Scan(&lib.sceneCount); err != nil {
		return nil, err
	}
	tagRows, err := db.Query(`SELECT tag_id, count(*) FROM scene_tag GROUP BY tag_id`)
	if err != nil {
		return nil, err
	}
	for tagRows.Next() {
		var id string
		var n int64
		if err := tagRows.Scan(&id, &n); err != nil {
			tagRows.Close()
			return nil, err
		}
		if lib.sceneCount > 0 {
			lib.tagShare[id] = float64(n) / float64(lib.sceneCount)
		}
	}
	tagRows.Close()
	if err := tagRows.Err(); err != nil {
		return nil, err
	}
	if lib.kinds, err = resolveTagKinds(db); err != nil {
		return nil, err
	}
	return lib, nil
}

func scanPairs(db dbx, query string, each func(a, b string)) error {
	rows, err := db.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return err
		}
		each(a, b)
	}
	return rows.Err()
}

func shortHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// performerScenePremise is the scene's hook when it has one, else the start
// of its description. A scene worded as if anyone in it were young has none,
// so it is never suggested.
func performerScenePremise(db dbx, sceneID, title, details string) string {
	var hook string
	_ = db.QueryRow(`SELECT coalesce(hook, '') FROM scene_hook WHERE scene_id = ?`, sceneID).Scan(&hook)
	if sceneHookMinor.MatchString(title + " " + details + " " + hook) {
		return ""
	}
	if hook != "" {
		return hook
	}
	// Without a hook: the description's sentences that aren't explicit.
	var clean []string
	for _, sentence := range performerTakeSentences(strings.Join(strings.Fields(details), " ")) {
		if !sceneHookExplicit.MatchString(sentence) && !performerTakeGraphic.MatchString(sentence) {
			clean = append(clean, sentence)
		}
	}
	text := strings.Join(clean, " ")
	if text == "" {
		return ""
	}
	if len(text) <= 220 {
		return text
	}
	cut := text[:220]
	if k := strings.LastIndex(cut, " "); k > 0 {
		cut = cut[:k]
	}
	return cut + "…"
}

// performerTakeFacts builds what one performer's bio is written from, and
// picks the never-played scene to suggest. Only what the bio says enters the
// hash, in a stable order.
func performerTakeFacts(db dbx, lib *performerTakeLibrary, id string) (performerTakeSource, error) {
	row := lib.performers[id]
	src := performerTakeSource{id: id, name: row.name}
	var bio, stable []string
	add := func(line string) {
		bio = append(bio, line)
		stable = append(stable, line)
	}
	enhanced := map[string]string{"Fake": "enhanced", "Natural": "natural"}[row.augmentation]
	var lookParts []string
	for _, part := range []string{
		strings.TrimSpace(row.hair) + map[bool]string{true: " hair", false: ""}[row.hair != ""],
		strings.ToLower(strings.TrimSpace(row.eyes)) + map[bool]string{true: " eyes", false: ""}[row.eyes != ""],
		map[bool]string{true: fmt.Sprintf("%d cm", row.height), false: ""}[row.height > 0],
		map[bool]string{true: enhanced + " breasts", false: ""}[enhanced != ""],
	} {
		if strings.TrimSpace(part) != "" {
			lookParts = append(lookParts, strings.TrimSpace(part))
		}
	}
	look := strings.Join(lookParts, ", ")
	if look != "" {
		add("Look: " + look)
	}
	var tattoos []string
	for _, part := range regexp.MustCompile(`[;\n]`).Split(row.tattoos, -1) {
		if part = strings.TrimSpace(part); part != "" && len(tattoos) < 2 {
			tattoos = append(tattoos, part)
		}
	}
	if len(tattoos) > 0 {
		add("Tattoos: " + strings.Join(tattoos, "; "))
	}

	// Her scenes.
	rows, err := db.Query(`SELECT s.scene_id, coalesce(s.title, ''), coalesce(s.details, ''), coalesce(s.scene_date, ''),
coalesce(s.studio_id, '') FROM scene_performer sp JOIN source_scene s ON s.scene_id = sp.scene_id WHERE sp.performer_id = ?`, id)
	if err != nil {
		return src, err
	}
	var scenes []performerTakeScene
	studioCount := map[string]int{}
	for rows.Next() {
		var s performerTakeScene
		var studioID string
		if err := rows.Scan(&s.id, &s.title, &s.details, &s.date, &studioID); err != nil {
			rows.Close()
			return src, err
		}
		s.studio = lib.studioName[studioID]
		s.plays = lib.plays[s.id]
		s.order = shortHash(id, s.id)
		if s.studio != "" && !strings.EqualFold(s.studio, row.name) {
			studioCount[s.studio]++
		}
		scenes = append(scenes, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return src, err
	}
	sort.Slice(scenes, func(a, b int) bool {
		if scenes[a].plays != scenes[b].plays {
			return scenes[a].plays > scenes[b].plays
		}
		return scenes[a].order < scenes[b].order
	})
	// Who she shares scenes with.
	together := map[string]int{}
	castRows, err := db.Query(`SELECT b.performer_id FROM scene_performer a
JOIN scene_performer b ON b.scene_id = a.scene_id AND b.performer_id <> a.performer_id WHERE a.performer_id = ?`, id)
	if err != nil {
		return src, err
	}
	for castRows.Next() {
		var other string
		if err := castRows.Scan(&other); err != nil {
			castRows.Close()
			return src, err
		}
		if lib.performers[other].gender == "FEMALE" {
			together[other]++
		}
	}
	castRows.Close()
	if err := castRows.Err(); err != nil {
		return src, err
	}
	// What her scenes lean on, against the whole library: themes and clothing.
	tagCount := map[string]int{}
	tagRows, err := db.Query(`SELECT st.tag_id, count(*) FROM scene_tag st JOIN scene_performer sp ON sp.scene_id = st.scene_id
WHERE sp.performer_id = ? GROUP BY st.tag_id`, id)
	if err != nil {
		return src, err
	}
	for tagRows.Next() {
		var tag string
		var n int
		if err := tagRows.Scan(&tag, &n); err != nil {
			tagRows.Close()
			return src, err
		}
		tagCount[tag] = n
	}
	tagRows.Close()
	if err := tagRows.Err(); err != nil {
		return src, err
	}
	type lifted struct {
		tag  string
		lift float64
	}
	var lifts []lifted
	for tag, n := range tagCount {
		kind, known := lib.kinds[tag]
		share := lib.tagShare[tag]
		if n < 4 || share <= 0 || len(scenes) == 0 || !known || (kind.kind != tagKindTheme && kind.kind != tagKindClothing) {
			continue
		}
		// A blunt or youth-sounding tag name would only be repeated.
		if name := lib.tagName[tag]; performerTakeGraphic.MatchString(name) || sceneHookMinor.MatchString(name) || performerTakeYoungTag.MatchString(name) {
			continue
		}
		lifts = append(lifts, lifted{tag, float64(n) / float64(len(scenes)) / share})
	}
	sort.Slice(lifts, func(a, b int) bool {
		if lifts[a].lift != lifts[b].lift {
			return lifts[a].lift > lifts[b].lift
		}
		return lifts[a].tag < lifts[b].tag
	})
	if len(lifts) > 6 {
		lifts = lifts[:6]
	}
	var liftText, liftNames []string
	topTag := ""
	for k, l := range lifts {
		if k == 0 {
			topTag = l.tag
		}
		if lib.kinds[l.tag].kind == tagKindTheme {
			liftText = append(liftText, lib.tagName[l.tag])
		}
		liftNames = append(liftNames, lib.tagName[l.tag])
	}

	// One scene of hers never played, preferring her most typical theme.
	for _, s := range scenes {
		if s.plays > 0 || len(strings.TrimSpace(s.details)) < performerTakeMinDetails || s.title == "" ||
			performerScenePremise(db, s.id, s.title, s.details) == "" {
			continue
		}
		if src.suggestID == "" {
			src.suggestID = s.id
		}
		if topTag != "" && sceneHasTag(db, s.id, topTag) {
			src.suggestID = s.id
			break
		}
	}
	src.themes = strings.Join(liftText, ", ")
	if len(liftNames) > 0 {
		bio = append(bio, "Common themes and outfits in her scenes: "+strings.Join(liftNames, ", "))
		stable = append(stable, "lean:"+strings.Join(sortedCopy(liftNames), ","))
	}

	type partner struct {
		id string
		n  int
	}
	var partners []partner
	for other, n := range together {
		if lib.performers[other].name != "" {
			partners = append(partners, partner{other, n})
		}
	}
	sort.Slice(partners, func(a, b int) bool {
		if partners[a].n != partners[b].n {
			return partners[a].n > partners[b].n
		}
		return partners[a].id < partners[b].id
	})
	if len(partners) > 2 {
		partners = partners[:2]
	}
	if len(partners) > 0 && partners[0].n >= 2 {
		var names []string
		for _, p := range partners {
			names = append(names, lib.performers[p.id].name)
		}
		add("Women she appears with most: " + strings.Join(names, ", "))
	}

	var studios []string
	for studio, n := range studioCount {
		// A name the bio's checks would refuse only costs the whole bio.
		if performerTakeGraphic.MatchString(studio) || sceneHookMinor.MatchString(studio) || performerBioAboutYou.MatchString(studio) {
			continue
		}
		studios = append(studios, fmt.Sprintf("%08d\x00%s", 1_000_000-n, studio))
	}
	sort.Strings(studios)
	var studioNames []string
	for _, s := range firstN(studios, 3) {
		studioNames = append(studioNames, s[strings.IndexByte(s, 0)+1:])
	}
	if len(studioNames) > 0 {
		add("Studios she appears with most: " + strings.Join(studioNames, ", "))
	}
	src.bioFacts = performerFactLines(bio)
	src.hash = shortHash(append([]string{row.name}, stable...)...)
	return src, nil
}

func performerFactLines(lines []string) string {
	out := make([]string, len(lines))
	for k, line := range lines {
		if strings.HasPrefix(line, "  ") {
			out[k] = line
		} else {
			out[k] = "- " + line
		}
	}
	return strings.Join(out, "\n")
}

func sortedCopy(items []string) []string {
	out := append([]string(nil), items...)
	sort.Strings(out)
	return out
}

func firstN(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

func sceneHasTag(db dbx, sceneID, tagID string) bool {
	ok, err := scanExists(db, `SELECT 1 FROM scene_tag WHERE scene_id = ? AND tag_id = ?`, sceneID, tagID)
	return err == nil && ok
}

func performerTakeSentences(text string) []string {
	marked := performerTakeSplit.ReplaceAllString(text, "$1\x00")
	var out []string
	for _, part := range strings.Split(marked, "\x00") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// performerBioClean returns the bio, or "" when it breaks a rule.
func performerBioClean(text string) string {
	line := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	line = strings.Trim(line, "\"“” ")
	if line == "" || performerTakeRefusal.MatchString(line) || sceneHookMinor.MatchString(line) ||
		performerTakeGraphic.MatchString(line) || performerBioAboutYou.MatchString(line) {
		return ""
	}
	if n := len(performerTakeSentences(line)); n < 2 || n > 5 {
		return ""
	}
	return line
}

func (s *llamaServer) performerBio(src performerTakeSource) (string, error) {
	facts := src.bioFacts
	if src.career != "" {
		facts = "- Career: " + src.career + "\n" + facts
	}
	messages := []map[string]string{
		{"role": "system", "content": performerBioVoice},
		{"role": "user", "content": "Performer: " + src.name + "\n" + facts + "\n\nWrite the bio."},
	}
	for try := 0; try < performerTakeTries; try++ {
		text, err := s.chatWith(messages, int64(try+1)*104729+int64(len(src.id)), performerBioTokens)
		if err != nil {
			return "", err
		}
		if bio := performerBioClean(text); bio != "" {
			return bio, nil
		}
	}
	return "", nil
}

// performerTakeSettings: performer takes ride on the scene hooks' writer.
func performerTakeSettings(db dbx) (bool, error) {
	enabled, _, err := sceneHookSettings(db)
	if err != nil || !enabled {
		return false, err
	}
	config, err := sidecarConfig(db)
	if err != nil {
		return false, err
	}
	return config.get("config").get("performer_takes").truthy(), nil
}

// performerTakeTargets: the performers asked for, then the ladder's top
// women, then Stash favourites.
func performerTakeTargets(db dbx) (targets []string, requested map[string]bool, err error) {
	requested = map[string]bool{}
	seen := map[string]bool{}
	asked, err := stringColumn(db, `SELECT t.performer_id FROM performer_take t JOIN source_performer p ON p.performer_id = t.performer_id
WHERE t.requested_at_ms IS NOT NULL ORDER BY t.requested_at_ms`)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range asked {
		requested[id] = true
		seen[id] = true
		targets = append(targets, id)
	}
	women, err := stringColumn(db, `SELECT performer_id FROM source_performer WHERE gender = 'FEMALE'`)
	if err != nil {
		return nil, nil, err
	}
	isWoman := map[string]bool{}
	for _, id := range women {
		isWoman[id] = true
	}
	ladder, err := currentMatchupLadder(db, nil, matchupRankedAnswers(jvObj()))
	if err != nil {
		return nil, nil, err
	}
	n := 0
	for _, entry := range ladder.arr {
		id := entry.get("performer_id").asString()
		if !isWoman[id] || seen[id] {
			continue
		}
		if n >= performerTakeLadder {
			break
		}
		seen[id] = true
		targets = append(targets, id)
		n++
	}
	favourites, err := stringColumn(db, `SELECT performer_id FROM source_performer WHERE favorite = 1 AND gender = 'FEMALE' ORDER BY performer_id`)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range favourites {
		if !seen[id] {
			seen[id] = true
			targets = append(targets, id)
		}
	}
	return targets, requested, nil
}

// performerTakeTodo lists performers whose notes are missing, asked for, or
// stale and older than the rewrite wait, up to one job's worth.
func performerTakeTodo(db dbx) ([]performerTakeSource, error) {
	enabled, err := performerTakeSettings(db)
	if err != nil || !enabled {
		return nil, err
	}
	facts, err := performerFactSettings(db)
	if err != nil {
		return nil, err
	}
	current := performerTakeWriterNow(facts)
	targets, requested, err := performerTakeTargets(db)
	if err != nil || len(targets) == 0 {
		return nil, err
	}
	lib, err := loadPerformerTakeLibrary(db)
	if err != nil {
		return nil, err
	}
	var todo []performerTakeSource
	for _, id := range targets {
		if len(todo) >= performerTakePerRun {
			break
		}
		if lib.performers[id].name == "" {
			continue
		}
		var have, writer string
		var writtenAt int64
		err := db.QueryRow(`SELECT input_hash, writer, written_at_ms FROM performer_take WHERE performer_id = ?`, id).Scan(&have, &writer, &writtenAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		exists := err == nil && have != ""
		if exists && !requested[id] && nowMs()-writtenAt < performerTakeRewriteMs && writer == current {
			continue // written recently: wait, even if something changed
		}
		src, err := performerTakeFacts(db, lib, id)
		if err != nil {
			return nil, err
		}
		src.requested = requested[id]
		if exists && !src.requested && src.hash == have && writer == current {
			continue
		}
		todo = append(todo, src)
	}
	return todo, nil
}

// storePerformerTake saves her notes. Facts whose source couldn't be read
// leave the earlier ones in place, and the notes marked as written without.
func storePerformerTake(db dbx, src performerTakeSource, bio string, facts []performerFact, withFacts bool) error {
	nullable := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	withFacts = withFacts && !src.tpdbFailed
	return withTxn(db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(context.Background(), `INSERT INTO performer_take
(performer_id, input_hash, bio, suggest_scene_id, facts, writer, written_at_ms, requested_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, NULL)
ON CONFLICT(performer_id) DO UPDATE SET input_hash=excluded.input_hash, take=NULL, bio=excluded.bio,
suggest_scene_id=excluded.suggest_scene_id, suggest_sentence=NULL, facts=excluded.facts,
writer=excluded.writer, written_at_ms=excluded.written_at_ms, requested_at_ms=NULL`,
			src.id, src.hash, nullable(bio), nullable(src.suggestID), src.themes, performerTakeWriterNow(withFacts), nowMs()); err != nil {
			return err
		}
		if !withFacts {
			return nil
		}
		return storePerformerFacts(conn, src, facts)
	})
}

type performerStashDetail struct{ career, tpdbID string }

// performerStashDetails reads career lengths and ThePornDB links from Stash
// (not synced into the sidecar); a failure leaves them out.
func performerStashDetails(base string, headers map[string]string, ids []string) map[string]performerStashDetail {
	out := map[string]performerStashDetail{}
	if len(ids) == 0 {
		return out
	}
	items := make([]jVal, len(ids))
	for k, id := range ids {
		items[k] = jvStr(id)
	}
	data, err := graphqlQuery(base, headers, `query CuratorPerformerDetails($ids: [ID!]) {
  findPerformers(ids: $ids, filter: {per_page: -1}) { performers { id career_length stash_ids { endpoint stash_id } } }
}`, jvObj(jvKey("ids", jvArr(items...))))
	if err != nil {
		warnLog(fmt.Sprintf("Could not read performer details from Stash: %v", err))
		return out
	}
	for _, p := range data.get("findPerformers").get("performers").arr {
		detail := performerStashDetail{career: strings.TrimSpace(p.get("career_length").asString())}
		for _, link := range p.get("stash_ids").arr {
			if isThePornDB(link.get("endpoint").asString()) {
				detail.tpdbID = link.get("stash_id").asString()
				break
			}
		}
		out[p.get("id").asString()] = detail
	}
	return out
}

// writePerformerTakes writes bios and picks facts with a running server. The
// bios come first: the server keeps the last prompt's beginning, so facts
// picked back to back read the instructions and examples once.
func writePerformerTakes(db dbx, writer *llamaServer, todo []performerTakeSource, progress func(done, n int)) (written, none int, err error) {
	withFacts, err := performerFactSettings(db)
	if err != nil {
		return 0, 0, err
	}
	ids := make([]string, len(todo))
	for k, src := range todo {
		ids[k] = src.id
	}
	bios := make([]string, len(todo))
	started := time.Now()
	for k, src := range todo {
		notePerformerTakeRun(db, "bios", ids, k, 0, 0)
		if bios[k], err = writer.performerBio(src); err != nil {
			return written, none, fmt.Errorf("performer %s: %w", src.id, err)
		}
	}
	bioPace := performerTakePace(started, len(todo))
	started = time.Now()
	for k, src := range todo {
		pace := 0.0
		if k > 0 {
			pace = bioPace + performerTakePace(started, k)
		}
		notePerformerTakeRun(db, "takes", ids, k, 0, pace)
		var facts []performerFact
		if withFacts {
			if facts, err = writer.performerFacts(src); err != nil {
				return written, none, fmt.Errorf("performer %s: %w", src.id, err)
			}
		}
		if bios[k] == "" && len(facts) == 0 {
			none++
		} else {
			written++
		}
		if err := storePerformerTake(db, src, bios[k], facts, withFacts); err != nil {
			return written, none, err
		}
		progress(k+1, len(todo))
	}
	if len(todo) > 0 {
		notePerformerTakeRun(db, "done", ids, len(ids), 0, bioPace+performerTakePace(started, len(todo)))
	}
	return written, none, nil
}

// performerTakeMemoryOK: enough free memory to run the model, or no way to
// tell (then the job goes ahead).
func performerTakeMemoryOK() (bool, int64) {
	free, known := memAvailable()
	return !known || free >= performerTakeMinFree, free
}

// performerTakeCheckInterval: how often the writer looks for performers
// needing a take when nobody asked for one.
const performerTakeCheckInterval = 30 * 60 * 1000

// performerTakeCheckDue: a take was asked for, or the last look is old.
func performerTakeCheckDue(db dbx) (bool, error) {
	if enabled, err := performerTakeSettings(db); err != nil || !enabled {
		return false, err
	}
	// A request made since the last check doesn't wait (one that couldn't be
	// met, for memory, waits like the rest: the check reads the library).
	if asked, err := scanExists(db, `SELECT 1 FROM performer_take WHERE requested_at_ms >
coalesce((SELECT checked_at_ms FROM performer_take_check WHERE check_id = 1), 0)`); err != nil || asked {
		return asked, err
	}
	recent, err := scanExists(db, `SELECT 1 FROM performer_take_check WHERE checked_at_ms > ?`, nowMs()-performerTakeCheckInterval)
	return !recent, err
}

func markPerformerTakeChecked(db dbx) {
	if _, err := db.Exec(`INSERT INTO performer_take_check (check_id, checked_at_ms) VALUES (1, ?)
ON CONFLICT(check_id) DO UPDATE SET checked_at_ms = excluded.checked_at_ms`, nowMs()); err != nil {
		warnLog(fmt.Sprintf("Could not note the performer take check: %v", err))
	}
}

// opGetPerformerTake returns Curator's notes on one performer: facts with
// their sources, a plain bio, and scenes. state: "off" (setting off), "none"
// (not written yet), "requested", "written", or "empty" (nothing usable).
func opGetPerformerTake(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_performer_take", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		id := strings.TrimSpace(payload.get("args").get("performer_id").asString())
		if id == "" {
			return jvNull(), errors.New("performer_id is required")
		}
		return getPerformerTake(db, id, settings)
	})
}

func getPerformerTake(db dbx, id string, settings jVal) (jVal, error) {
	out := jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("performer_id", jvStr(id)))
	enabled, err := performerTakeSettings(db)
	if err != nil {
		return jvNull(), err
	}
	out.set("enabled", jvBool(enabled))
	if enabled {
		if err := performerTakeChips(db, id, settings, &out); err != nil {
			return jvNull(), err
		}
	}
	var bio, suggestID sql.NullString
	var writer, themes string
	var writtenAt int64
	var requestedAt sql.NullInt64
	err = db.QueryRow(`SELECT bio, suggest_scene_id, facts, writer, written_at_ms, requested_at_ms
FROM performer_take WHERE performer_id = ?`, id).Scan(&bio, &suggestID, &themes, &writer, &writtenAt, &requestedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return jvNull(), err
	}
	if enabled {
		run, err := loadPerformerTakeRun(db)
		if err != nil {
			return jvNull(), err
		}
		if queue := performerTakeQueue(run, id, requestedAt.Valid); queue.kind != jNull {
			out.set("queue", queue)
		}
	}
	if err != nil { // no row
		out.set("state", jvStr(map[bool]string{true: "none", false: "off"}[enabled]))
		return out, nil
	}
	facts, err := performerFactList(db, id)
	if err != nil {
		return jvNull(), err
	}
	state := "written"
	if writtenAt == 0 {
		state = "requested"
	} else if !bio.Valid && len(facts.arr) == 0 {
		state = "empty"
	}
	if requestedAt.Valid {
		out.set("requested", jvBool(true))
	}
	out.set("state", jvStr(state))
	if writtenAt > 0 {
		if strings.HasPrefix(themes, "- ") {
			themes = "" // written before version 4: a list of facts
		}
		layout, err := performerTakeLayout(db, id, suggestID.String, themes)
		if err != nil {
			return jvNull(), err
		}
		out.set("layout", layout)
		out.set("written_at_ms", jvInt(writtenAt))
		out.set("writer", jvStr(writer))
	}
	if len(facts.arr) > 0 {
		out.set("facts", facts)
	}
	if bio.Valid {
		out.set("bio", jvStr(bio.String))
	}
	return out, nil
}

// opRewritePerformerTake asks for a (re)write of one performer's take: the
// Rewrite button, or the first open of a performer without one. The hook
// writer picks it up on its next run.
func opRewritePerformerTake(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "rewrite_performer_take", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		id := strings.TrimSpace(payload.get("args").get("performer_id").asString())
		if id == "" {
			return jvNull(), errors.New("performer_id is required")
		}
		enabled, err := performerTakeSettings(db)
		if err != nil {
			return jvNull(), err
		}
		if !enabled {
			return jvNull(), errors.New("performer takes are off")
		}
		known, err := scanExists(db, `SELECT 1 FROM source_performer WHERE performer_id = ?`, id)
		if err != nil {
			return jvNull(), err
		}
		if !known {
			return jvNull(), fmt.Errorf("unknown performer %s", id)
		}
		if _, err := db.Exec(`INSERT INTO performer_take (performer_id, input_hash, facts, writer, written_at_ms, requested_at_ms)
VALUES (?, '', '', '', 0, ?)
ON CONFLICT(performer_id) DO UPDATE SET requested_at_ms = excluded.requested_at_ms`, id, nowMs()); err != nil {
			return jvNull(), err
		}
		return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("performer_id", jvStr(id)), jvKey("requested", jvBool(true))), nil
	})
}

// performerTakeAvailability: whether performer takes are on, and who has
// notes (the ladder shows a Notes button for them).
func performerTakeAvailability(db dbx) (bool, jVal, error) {
	enabled, err := performerTakeSettings(db)
	if err != nil || !enabled {
		return false, jvArr(), err
	}
	ids, err := stringColumn(db, `SELECT performer_id FROM performer_take t
WHERE bio IS NOT NULL OR EXISTS (SELECT 1 FROM performer_fact f WHERE f.performer_id = t.performer_id AND f.hidden_at_ms IS NULL)
ORDER BY performer_id`)
	if err != nil {
		return false, jvArr(), err
	}
	out := make([]jVal, len(ids))
	for k, id := range ids {
		out[k] = jvStr(id)
	}
	return true, jvArr(out...), nil
}

// performerTakeChips adds the live numbers shown beside a take: ladder place
// (once she's on the ladder), plays of her scenes and how many she has.
func performerTakeChips(db dbx, id string, settings jVal, out *jVal) error {
	ladder, err := currentMatchupLadder(db, []string{id}, matchupRankedAnswers(settings))
	if err != nil {
		return err
	}
	for k, entry := range ladder.arr {
		if entry.get("performer_id").asString() == id {
			if entry.get("answers").kind == jNum && pythonInt(entry.get("answers")) > 0 {
				out.set("ladder_rank", jvInt(int64(k+1)))
				out.set("ladder_size", jvInt(int64(len(ladder.arr))))
			}
			break
		}
	}
	var scenes, plays int64
	if err := db.QueryRow(`SELECT count(*), coalesce(sum(c.play_count), 0) FROM scene_performer sp
JOIN counted_scene_play c ON c.scene_id = sp.scene_id WHERE sp.performer_id = ?`, id).Scan(&scenes, &plays); err != nil {
		return err
	}
	out.set("scenes", jvInt(scenes))
	out.set("plays", jvInt(plays))
	var won, matchups int64
	if err := db.QueryRow(`SELECT coalesce(sum((outcome = 'left') = (left_performer_id = ?)), 0), count(*) FROM performer_matchup
WHERE (left_performer_id = ? OR right_performer_id = ?) AND outcome IN ('left', 'right')`, id, id, id).Scan(&won, &matchups); err != nil {
		return err
	}
	out.set("matchups", jvInt(matchups))
	out.set("matchups_won", jvInt(won))
	return nil
}
