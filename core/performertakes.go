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

// Curator's take on a performer: a paragraph in Curator's voice on where
// she's at her best, built from her scenes in the library and the user's
// matchups, ending on one scene of hers never played. With it, a plain bio
// that an opt-in setting may write into Stash's empty bio fields. Both are
// written by Qwen3 4B (a bigger model than the hooks' Llama 3.2 3B: these
// read many facts at once) after the hooks and scene takes, in the same job.
const (
	performerTakeWriter = "qwen3-4b-2507-q4km/performer-v3"
	// performerTakeContext: tokens of context; the facts run to ~1,500.
	performerTakeContext = 4096
	// performerTakeLadder: the ladder's top performers get a take unasked.
	performerTakeLadder = 50
	// performerTakePerRun caps one job: each performer takes a minute or two
	// on a small CPU, and the job comes back for the rest.
	performerTakePerRun = 10
	performerTakeTries  = 2
	performerTakeTokens = 380
	performerBioTokens  = 200
	// performerTakeRewriteMs: a changed take waits this long since it was
	// written before it is rewritten unasked.
	performerTakeRewriteMs = 14 * 24 * 3600 * 1000
	// performerTakeMinFree: the model needs ~3.1 GB while writing.
	performerTakeMinFree = 3_500_000_000
	// performerTakeScenes: her scenes shown to the model.
	performerTakeScenes = 7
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

const performerTakeVoice = `You are Curator, talking to the user ("you") as a friend who knows their adult video library inside out, giving your honest take on one performer. Talk like a person over a beer: plain words, short sentences, an opinion you'd stand behind. Start with what she's best at, then show it with what happens in one or two of her scenes. You may mention how she does in your matchups (where you pick which of two performers you prefer). Use only the facts given; skip any that don't help the point. One paragraph, 4-6 sentences, plain text. Quotation marks are only for scene titles, copied exactly from the facts. Frank is fine; don't describe sex acts in detail. Everyone is an adult; don't mention ages.`

// performerTakeBias makes the model's stock praise less likely while it picks
// words, which costs no extra tries. Naming the words in the prompt only
// makes it use them more.
var performerTakeBias = func() [][2]any {
	var bias [][2]any
	for weight, words := range map[float64][]string{
		-4: {" presence", " grounded", " effortless", " magnetic", " commanding", "—", " —"},
		-3: {" confidence", " confident", " quiet", " quietly", " energy", " rare", " –", " vibe", " spark", " raw", " intensity", " edge"},
	} {
		for _, word := range words {
			bias = append(bias, [2]any{word, weight})
		}
	}
	return bias
}()

// performerTakeExamples: facts and a take for made-up performers, given to
// the model as earlier turns. A small model copies how these read far better
// than it follows rules about style.
var performerTakeExamples = [][2]string{
	{`Performer: Mara Vale
- Look: Red hair, green eyes, 178 cm, natural breasts
- Some of her scenes in your library (premise; co-stars; how often you played it):
  - "Overtime" (Office Hours): The printer jams the night before a deadline and she refuses to call IT. | with: Kaia Rose | one you replay (3+ plays)
  - "Do Not Disturb" (Late Shift): A hotel manager insists on checking every pillow herself. | with: - | you played it once or twice
- Her scenes lean on: Office, Boss, Hotel
- In your library: 41 scenes dated 2015-2024; you've played a fair share of them
- Women she shares the most scenes with: Kaia Rose (6 scenes)
- One of hers you never played (the only scene you may suggest): "Night Audit": She finds a gap in the hotel's books and makes the new clerk stay until it's explained.
- Your matchups with her: you usually pick her

Write your take on her. If you bring up your matchups, keep to this: you usually pick her. End with one sentence that names "Night Audit", says you never played it, and gives a reason to try it.`,
		`Mara Vale is funniest when she's losing an argument. In "Overtime" it's with a printer: the deadline is tomorrow, she won't call IT, and half the fun is watching her run out of patience. Give her a name badge and a rule to enforce and she's off, like the hotel manager who has to check every pillow herself. You usually pick her in your matchups, and I'd credit the comedy before the red hair. You never played "Night Audit", where she keeps the new clerk late over a gap in the books, and nobody in your library is better at being unreasonable about paperwork.`},
	{`Performer: Jo Lin
- Look: Black hair, brown eyes, 160 cm
- Tattoos: Koi on right thigh
- You marked her a favourite in Stash
- Some of her scenes in your library (premise; co-stars; how often you played it):
  - "Leg Day" (Sweatbox): Her trainer says one more set and she takes it as a dare. | with: Dana Cruz | one you replay (3+ plays)
  - "Lost Bet" (Sweatbox): She loses at arm wrestling and demands a rematch on the spot. | with: - | one you replay (3+ plays)
- Her scenes lean on: Gym, Yoga, Outdoor
- In your library: 12 scenes dated 2019-2023; you've played most of them
- One of hers you never played (the only scene you may suggest): "Cooldown": A massage after the race turns into a second race.
- Your matchups with her: you almost always pick her, though she has lost a few

Write your take on her. If you bring up your matchups, keep to this: you almost always pick her, though she has lost a few. End with one sentence that names "Cooldown", says you never played it, and gives a reason to try it.`,
		`Jo Lin can't let anything go, and that's the whole appeal. Tell her one more set, like the trainer does in "Leg Day", and she hears a dare. She loses an arm wrestle in "Lost Bet" and wants the rematch before she's even sat back down. Most performers do a gym scene in gym clothes; she does it like there's a medal. She's lost you a matchup or two, though I couldn't tell you how. "Cooldown" is the one you never played: it starts as a massage after a race, and of course she turns that into a race as well.`},
	{`Performer: Ivy Marsh
- Look: Blonde hair, blue eyes, 165 cm, enhanced breasts
- Some of her scenes in your library (premise; co-stars; how often you played it):
  - "Sugar" (Cul-de-Sac): The neighbour comes over to borrow sugar for the third time this week. | with: - | you played it once or twice
  - "Open House" (Cul-de-Sac): An estate agent shows a couple a house she clearly can't sell. | with: Mara Vale | never played
- Her scenes lean on: Neighbor, Housewife, Cheating
- In your library: 63 scenes dated 2011-2022; you've played a few of them
- Your matchups with her: it's about even

Write your take on her. If you bring up your matchups, keep to this: it's about even. Don't suggest a scene to watch.`,
		`Ivy Marsh is a terrible liar, and she's at her best when the story needs one. She's on her third cup of borrowed sugar this week in "Sugar" and still acts like it's about the baking. Neighbours, housewives, an estate agent with a house she can't sell: it's always someone with a flimsy excuse, and she never bothers to make it a better one. Your matchups have her about even, which sounds right if you only know the few you've played. With 63 scenes sitting there, you've barely met her.`},
}

const performerBioVoice = `Write a neutral performer bio for a media library's performer page: 3 sentences, third person, factual, no praise or opinion. Use only the facts given.

Example, for a made-up performer:
"Mara Vale has been active since 2015. She is a red-haired performer, 178 cm tall, with a sleeve tattoo on her left arm. Her scenes are mostly office and hotel stories for studios such as Office Hours and Late Shift, often with Kaia Rose."`

var (
	// Graphic words: kept out of bios and out of the facts' premises (the
	// model repeats what it's handed); a take itself may be blunt.
	performerTakeGraphic = regexp.MustCompile(`(?i)\b(cum\w*|cocks?|dicks?|pussy|fuck\w*|creampie\w*|anal|blow ?jobs?|squirt\w*|deepthroat\w*|gang ?bang\w*|orgasm\w*|facials?|getting laid|coming (all )?over|all over (her|your|his) (face|body|tits))\b`)
	performerTakeRefusal = regexp.MustCompile(`(?i)^(i'm not|i am not|i can't|i cannot|i won't|i will not|sorry|as an ai|unfortunately)`)
	// A sentence that calls a scene unplayed.
	performerTakeUnplayed = regexp.MustCompile(`(?i)(haven.t (seen|watched|tried|played)|never[- ](seen|watched|tried|played)|unplayed)`)
	performerTakeSplit    = regexp.MustCompile(`([.!?])\s+`)
	// A bio is about her, not about the user.
	performerBioAboutYou = regexp.MustCompile(`(?i)\b(you|your|played|plays|matchups?|favou?rites?|ladder|rank\w*)\b`)
)

// performerTakeSource is what one performer's take and bio are written from.
type performerTakeSource struct {
	id, name     string
	facts        string // the take's facts, in prompt form
	bioFacts     string
	hash         string // over the stable parts of the facts
	suggestID    string // the never-played scene the take may end on
	suggestTitle string
	played       []string // titles among her facts the user has played
	record       string   // how her matchups go, in words; "" when too few
	career       string   // filled in by the task, from Stash
	requested    bool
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
	nameList   []string // every performer name, for the invented-name check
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
		if len(r.name) >= 5 {
			lib.nameList = append(lib.nameList, r.name)
		}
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
	sort.Slice(lib.nameList, func(a, b int) bool { return len(lib.nameList[a]) > len(lib.nameList[b]) })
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

// performerPlaysWords puts plays in buckets: only crossing one changes a take.
func performerPlaysWords(plays int64) string {
	switch {
	case plays <= 0:
		return "never played"
	case plays <= 2:
		return "you played it once or twice"
	default:
		return "one you replay (3+ plays)"
	}
}

// performerMatchupWords puts a matchup record in a bucket.
func performerMatchupWords(won, lost int) string {
	share := float64(won) / float64(won+lost)
	switch {
	case lost == 0:
		return "you have picked her every time so far"
	case share >= 0.8:
		return "you almost always pick her, though she has lost a few"
	case share >= 0.6:
		return "you usually pick her"
	case share >= 0.4:
		return "it's about even"
	default:
		return "you usually pick the other performer"
	}
}

func performerPlayedShareWords(played, total int) string {
	if total == 0 || played == 0 {
		return "you haven't played any of them yet"
	}
	share := float64(played) / float64(total)
	switch {
	case share < 0.25:
		return "you've played a few of them"
	case share < 0.6:
		return "you've played a fair share of them"
	default:
		return "you've played most of them"
	}
}

func shortHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// performerScenePremise is the scene's hook when it has one, else the start
// of its description.
func performerScenePremise(db dbx, sceneID, details string) string {
	var hook string
	if err := db.QueryRow(`SELECT coalesce(hook, '') FROM scene_hook WHERE scene_id = ?`, sceneID).Scan(&hook); err == nil && hook != "" {
		return hook
	}
	// Without a hook: the description's sentences that aren't explicit, so
	// the model isn't handed words it would repeat.
	var clean []string
	for _, sentence := range performerTakeSentences(strings.Join(strings.Fields(details), " ")) {
		if !sceneHookExplicit.MatchString(sentence) && !performerTakeGraphic.MatchString(sentence) && !sceneHookMinor.MatchString(sentence) {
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

// performerTakeFacts builds one performer's facts. Lines that change often
// (plays, matchup record, played share) are written in buckets, and only the
// stable form enters the hash; the suggested scene stays out of the hash, so
// playing it hides its sentence instead of causing a rewrite.
func performerTakeFacts(db dbx, lib *performerTakeLibrary, id string) (performerTakeSource, error) {
	row := lib.performers[id]
	src := performerTakeSource{id: id, name: row.name}
	var facts, bio, stable []string
	add := func(line string, inHash bool) {
		facts = append(facts, line)
		if inHash {
			stable = append(stable, line)
		}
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
		add("Look: "+look, true)
		bio = append(bio, "Look: "+look)
	}
	var tattoos []string
	for _, part := range regexp.MustCompile(`[;\n]`).Split(row.tattoos, -1) {
		if part = strings.TrimSpace(part); part != "" && len(tattoos) < 2 {
			tattoos = append(tattoos, part)
		}
	}
	if len(tattoos) > 0 {
		add("Tattoos: "+strings.Join(tattoos, "; "), true)
		bio = append(bio, "Tattoos: "+strings.Join(tattoos, "; "))
	}
	if row.favorite {
		add("You marked her a favourite in Stash", true)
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
	sceneIDs := map[string]bool{}
	for _, s := range scenes {
		sceneIDs[s.id] = true
	}
	// Who is in her scenes.
	cast := map[string][]string{}
	together := map[string]int{}
	castRows, err := db.Query(`SELECT b.scene_id, b.performer_id FROM scene_performer a
JOIN scene_performer b ON b.scene_id = a.scene_id AND b.performer_id <> a.performer_id WHERE a.performer_id = ?
ORDER BY b.scene_id, b.performer_id`, id)
	if err != nil {
		return src, err
	}
	for castRows.Next() {
		var sceneID, other string
		if err := castRows.Scan(&sceneID, &other); err != nil {
			castRows.Close()
			return src, err
		}
		cast[sceneID] = append(cast[sceneID], other)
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
		if name := lib.tagName[tag]; performerTakeGraphic.MatchString(name) || sceneHookMinor.MatchString(name) {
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
	var best *performerTakeScene
	bestPremise := ""
	for k := range scenes {
		s := &scenes[k]
		if s.plays > 0 || len(strings.TrimSpace(s.details)) < performerTakeMinDetails || s.title == "" || sceneHookMinor.MatchString(s.title) {
			continue
		}
		premise := performerScenePremise(db, s.id, s.details)
		if premise == "" {
			continue
		}
		if best == nil {
			best, bestPremise = s, premise
		}
		if topTag != "" && sceneHasTag(db, s.id, topTag) {
			best, bestPremise = s, premise
			break
		}
	}
	suggestLine := ""
	if best != nil {
		src.suggestID, src.suggestTitle = best.id, best.title
		suggestLine = fmt.Sprintf(`One of hers you never played (the only scene you may suggest): "%s": %s`, best.title, bestPremise)
	}

	// Her scenes, as premises: the most played first, then a fixed sample.
	shown := 0
	var sceneLines []string
	for _, s := range scenes {
		if shown >= performerTakeScenes {
			break
		}
		if len(strings.TrimSpace(s.details)) < performerTakeMinDetails || s.title == "" || s.id == src.suggestID || sceneHookMinor.MatchString(s.title+" "+s.studio) {
			continue
		}
		premise := performerScenePremise(db, s.id, s.details)
		if premise == "" {
			continue
		}
		var with []string
		for _, other := range cast[s.id] {
			if len(with) < 3 && lib.performers[other].name != "" {
				with = append(with, lib.performers[other].name)
			}
		}
		withText := "-"
		if len(with) > 0 {
			withText = strings.Join(with, ", ")
		}
		studio := s.studio
		if studio == "" {
			studio = "unknown studio"
		}
		sceneLines = append(sceneLines, fmt.Sprintf(`  - "%s" (%s): %s | with: %s | %s`,
			s.title, studio, premise, withText, performerPlaysWords(s.plays)))
		if s.plays > 0 {
			src.played = append(src.played, s.title)
		}
		shown++
	}
	if len(sceneLines) > 0 {
		add("Some of her scenes in your library (premise; co-stars; how often you played it):", true)
		for _, line := range sceneLines {
			add(line, true)
		}
	}
	if len(liftText) > 0 {
		add("Her scenes lean on: "+strings.Join(liftText, ", "), false)
		stable = append(stable, "lean:"+strings.Join(sortedCopy(liftNames), ","))
		bio = append(bio, "Common themes and outfits in her scenes: "+strings.Join(liftNames, ", "))
	}
	played, minYear, maxYear := 0, "", ""
	for _, s := range scenes {
		if s.plays > 0 {
			played++
		}
		if len(s.date) >= 4 {
			year := s.date[:4]
			if minYear == "" || year < minYear {
				minYear = year
			}
			if year > maxYear {
				maxYear = year
			}
		}
	}
	span := ""
	if minYear != "" {
		span = fmt.Sprintf(" dated %s-%s", minYear, maxYear)
	}
	add(fmt.Sprintf("In your library: %d scenes%s; %s", len(scenes), span, performerPlayedShareWords(played, len(scenes))), true)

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
		var parts, names []string
		for _, p := range partners {
			parts = append(parts, fmt.Sprintf("%s (%d scenes)", lib.performers[p.id].name, p.n))
			names = append(names, lib.performers[p.id].name)
		}
		add("Women she shares the most scenes with: "+strings.Join(parts, "; "), false)
		stable = append(stable, "with:"+strings.Join(names, ","))
		bio = append(bio, "Women she appears with most: "+strings.Join(names, ", "))
	}

	if suggestLine != "" {
		add(suggestLine, false)
	}

	// Matchups: the user picks one of two performers.
	won, lost, err := performerMatchupRecord(db, lib, id)
	if err != nil {
		return src, err
	}
	if len(won)+len(lost) >= 3 {
		words := performerMatchupWords(len(won), len(lost))
		add("Your matchups with her: "+words, true)
		src.record = words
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
		bio = append(bio, "Studios she appears with most: "+strings.Join(studioNames, ", "))
	}
	src.facts = performerFactLines(facts)
	src.bioFacts = performerFactLines(bio)
	src.hash = shortHash(append([]string{performerTakeWriter, row.name}, stable...)...)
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

// performerMatchupRecord lists the names she won and lost against, most
// recent first. Ties don't count.
func performerMatchupRecord(db dbx, lib *performerTakeLibrary, id string) (won, lost []string, err error) {
	rows, err := db.Query(`SELECT left_performer_id, right_performer_id, outcome FROM performer_matchup
WHERE (left_performer_id = ? OR right_performer_id = ?) AND outcome IN ('left', 'right')
ORDER BY occurred_at_ms DESC, matchup_id DESC`, id, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var left, right, outcome string
		if err := rows.Scan(&left, &right, &outcome); err != nil {
			return nil, nil, err
		}
		other := right
		if right == id {
			other = left
		}
		name := lib.performers[other].name
		if name == "" {
			continue
		}
		if (outcome == "left") == (left == id) {
			won = append(won, name)
		} else {
			lost = append(lost, name)
		}
	}
	return won, lost, rows.Err()
}

// performerTakeClean returns the take in text, or "" when there's nothing to
// keep: a refusal, youth wording, or too little text. How to write is the
// prompt's job; the checks only guard what would be wrong to show. A
// sentence that names a performer outside her facts, or calls a scene
// unplayed that the user has played, is dropped. suggest is the closing part
// that suggests the given never-played scene, if any.
func performerTakeClean(text string, src performerTakeSource, lib *performerTakeLibrary) (take, suggest string) {
	line := strings.Join(strings.Fields(strings.ReplaceAll(text, "*", "")), " ")
	line = performerTakeUnwrap(line)
	if line == "" || performerTakeRefusal.MatchString(line) || sceneHookMinor.MatchString(line) {
		return "", ""
	}
	var kept []string
	for _, sentence := range performerTakeSentences(line) {
		if performerTakeNamesStranger(sentence, src, lib) || performerTakeWrongUnplayed(sentence, src) {
			continue
		}
		kept = append(kept, sentence)
	}
	if len(kept) < 2 {
		return "", ""
	}
	return strings.Join(kept, " "), performerTakeSuggestion(kept, src.suggestTitle)
}

// performerTakeUnwrap strips quotes around the whole text, not a title's at
// either end.
func performerTakeUnwrap(line string) string {
	for _, pair := range [][2]string{{"\"", "\""}, {"“", "”"}} {
		inner, opened := strings.CutPrefix(line, pair[0])
		inner, closed := strings.CutSuffix(inner, pair[1])
		if opened && closed && strings.Count(inner, pair[0])%2 == 0 && !strings.HasPrefix(inner, pair[0]) {
			first := strings.Index(inner, pair[0])
			if first < 0 || first > 0 && inner[first-1] == ' ' {
				return strings.TrimSpace(inner)
			}
		}
	}
	return line
}

// performerTakeNamesStranger: the sentence names a library performer who
// isn't in her facts. Scene titles may contain any name.
func performerTakeNamesStranger(sentence string, src performerTakeSource, lib *performerTakeLibrary) bool {
	for _, name := range lib.nameList {
		if name != src.name && strings.Contains(name, " ") && wordContains(sentence, name) && !strings.Contains(src.facts, name) {
			return true
		}
	}
	return false
}

// performerTakeWrongUnplayed: the sentence calls a scene unplayed that the
// user has played.
func performerTakeWrongUnplayed(sentence string, src performerTakeSource) bool {
	if !performerTakeUnplayed.MatchString(sentence) || src.suggestTitle != "" && performerTakeMentions(sentence, src.suggestTitle) {
		return false
	}
	for _, title := range src.played {
		if performerTakeMentions(sentence, title) {
			return true
		}
	}
	return false
}

// performerTakeSuggestion is the end of the take from where it turns to the
// suggested scene, so all of it can be hidden once that scene is played. A
// mention earlier than the last three sentences is taken alone.
func performerTakeSuggestion(sentences []string, title string) string {
	if title == "" {
		return ""
	}
	for k, sentence := range sentences {
		if !performerTakeMentions(sentence, title) {
			continue
		}
		if k < len(sentences)-3 {
			return sentence
		}
		if k > 1 && performerTakeUnplayed.MatchString(sentences[k-1]) {
			k-- // "The one you never played?"
		}
		return strings.Join(sentences[k:], " ")
	}
	return ""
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

// performerTakeMentions: a sentence names a title (its first words are
// enough; models shorten long titles).
func performerTakeMentions(sentence, title string) bool {
	plain := strings.NewReplacer("’", "'", "‘", "'", "“", "\"", "”", "\"")
	sentence, title = plain.Replace(sentence), plain.Replace(title)
	key := strings.ToLower(strings.TrimSpace(title))
	// Episode and part suffixes ("Snack On This - S14:E2") get dropped.
	if k := strings.Index(key, " - "); k >= 6 {
		key = key[:k]
	}
	if len(key) > 18 {
		key = key[:18]
	}
	return strings.Contains(strings.ToLower(sentence), strings.TrimSpace(key))
}

// wordContains: text contains phrase as whole words.
func wordContains(text, phrase string) bool {
	return wordIndex(text, phrase) >= 0
}

// wordIndex is where text has phrase as whole words, or -1.
func wordIndex(text, phrase string) int {
	for start := 0; ; {
		k := strings.Index(text[start:], phrase)
		if k < 0 {
			return -1
		}
		k += start
		before := k == 0 || !isWordByte(text[k-1])
		after := k+len(phrase) == len(text) || !isWordByte(text[k+len(phrase)])
		if before && after {
			return k
		}
		start = k + 1
	}
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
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

// performerTakeAsk closes the prompt with what holds for this performer.
func performerTakeAsk(src performerTakeSource) string {
	ask := "Write your take on her."
	if src.record != "" {
		ask += " If you bring up your matchups, keep to this: " + src.record + "."
	}
	if src.suggestTitle == "" {
		return ask + " Don't suggest a scene to watch."
	}
	return ask + ` End with one sentence that names "` + src.suggestTitle + `", says you never played it, and gives a reason to try it.`
}

func performerTakeMessages(src performerTakeSource) []map[string]string {
	facts := src.facts
	if src.career != "" {
		facts = "- Career: " + src.career + "\n" + facts
	}
	messages := []map[string]string{{"role": "system", "content": performerTakeVoice}}
	for _, example := range performerTakeExamples {
		messages = append(messages, map[string]string{"role": "user", "content": example[0]},
			map[string]string{"role": "assistant", "content": example[1]})
	}
	messages = append(messages, map[string]string{"role": "user", "content": "Performer: " + src.name + "\n" + facts + "\n\n" + performerTakeAsk(src)})
	return messages
}

func (s *llamaServer) performerTake(src performerTakeSource, lib *performerTakeLibrary) (take, suggest string, err error) {
	messages := performerTakeMessages(src)
	for try := 0; try < performerTakeTries; try++ {
		text, err := s.chatBiased(messages, int64(try+1)*7919+int64(len(src.id)), performerTakeTokens, performerTakeBias)
		if err != nil {
			return "", "", err
		}
		if take, suggest := performerTakeClean(text, src, lib); take != "" {
			return take, suggest, nil
		}
	}
	return "", "", nil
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

// performerTakeTodo lists performers whose take is missing, asked for, or
// stale and older than the rewrite wait, up to one job's worth.
func performerTakeTodo(db dbx) ([]performerTakeSource, *performerTakeLibrary, error) {
	enabled, err := performerTakeSettings(db)
	if err != nil || !enabled {
		return nil, nil, err
	}
	targets, requested, err := performerTakeTargets(db)
	if err != nil || len(targets) == 0 {
		return nil, nil, err
	}
	lib, err := loadPerformerTakeLibrary(db)
	if err != nil {
		return nil, nil, err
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
			return nil, nil, err
		}
		exists := err == nil && have != ""
		if exists && !requested[id] && nowMs()-writtenAt < performerTakeRewriteMs && writer == performerTakeWriter {
			continue // written recently: wait, even if something changed
		}
		src, err := performerTakeFacts(db, lib, id)
		if err != nil {
			return nil, nil, err
		}
		src.requested = requested[id]
		if exists && !src.requested && src.hash == have && writer == performerTakeWriter {
			continue
		}
		todo = append(todo, src)
	}
	return todo, lib, nil
}

func storePerformerTake(db dbx, src performerTakeSource, take, suggest, bio string) error {
	nullable := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	suggestID := src.suggestID
	if suggest == "" {
		suggestID = ""
	}
	return withTxn(db, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO performer_take
(performer_id, input_hash, take, bio, suggest_scene_id, suggest_sentence, facts, writer, written_at_ms, requested_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
ON CONFLICT(performer_id) DO UPDATE SET input_hash=excluded.input_hash, take=excluded.take, bio=excluded.bio,
suggest_scene_id=excluded.suggest_scene_id, suggest_sentence=excluded.suggest_sentence, facts=excluded.facts,
writer=excluded.writer, written_at_ms=excluded.written_at_ms, requested_at_ms=NULL`,
			src.id, src.hash, nullable(take), nullable(bio), nullable(suggestID), nullable(suggest), src.facts,
			performerTakeWriter, nowMs())
		return err
	})
}

// performerCareers reads career lengths from Stash (not synced into the
// sidecar); a failure leaves them out.
func performerCareers(base string, headers map[string]string, ids []string) map[string]string {
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	items := make([]jVal, len(ids))
	for k, id := range ids {
		items[k] = jvStr(id)
	}
	data, err := graphqlQuery(base, headers, `query CuratorPerformerCareers($ids: [ID!]) {
  findPerformers(ids: $ids, filter: {per_page: -1}) { performers { id career_length } }
}`, jvObj(jvKey("ids", jvArr(items...))))
	if err != nil {
		warnLog(fmt.Sprintf("Could not read career lengths from Stash: %v", err))
		return out
	}
	for _, p := range data.get("findPerformers").get("performers").arr {
		if career := strings.TrimSpace(p.get("career_length").asString()); career != "" {
			out[p.get("id").asString()] = career
		}
	}
	return out
}

// writePerformerTakes writes takes and bios with a running server. The bios
// come first: the server keeps the last prompt's beginning, so takes written
// back to back read the voice and examples once.
func writePerformerTakes(db dbx, writer *llamaServer, todo []performerTakeSource, lib *performerTakeLibrary, progress func(done, n int)) (written, none int, err error) {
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
		take, suggest, err := writer.performerTake(src, lib)
		if err != nil {
			return written, none, fmt.Errorf("performer %s: %w", src.id, err)
		}
		if take == "" {
			none++
		} else {
			written++
		}
		if err := storePerformerTake(db, src, take, suggest, bios[k]); err != nil {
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

// opGetPerformerTake returns Curator's take and bio for one performer. Once
// the scene the take suggests has been played, that sentence is left out.
// state: "off" (setting off), "none" (not written yet), "requested",
// "written", or "empty" (written, no try passed the checks).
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
		var take, bio, suggestID, suggestSentence sql.NullString
		var writer, facts string
		var writtenAt int64
		var requestedAt sql.NullInt64
		err = db.QueryRow(`SELECT take, bio, suggest_scene_id, suggest_sentence, facts, writer, written_at_ms, requested_at_ms
FROM performer_take WHERE performer_id = ?`, id).Scan(&take, &bio, &suggestID, &suggestSentence, &facts, &writer, &writtenAt, &requestedAt)
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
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
		state := "written"
		if writtenAt == 0 {
			state = "requested"
		} else if !take.Valid {
			state = "empty"
		}
		if requestedAt.Valid {
			out.set("requested", jvBool(true))
		}
		text, unplayed := take.String, ""
		if take.Valid && suggestID.Valid && suggestSentence.Valid {
			var plays int64
			_ = db.QueryRow(`SELECT coalesce(play_count, 0) FROM counted_scene_play WHERE scene_id = ?`, suggestID.String).Scan(&plays)
			if plays > 0 {
				text = performerTakeWithout(text, suggestSentence.String)
			} else {
				unplayed = suggestID.String
				out.set("suggest_scene_id", jvStr(unplayed))
			}
		}
		out.set("state", jvStr(state))
		if take.Valid {
			out.set("take", jvStr(text))
			if err := performerTakeLayout(db, id, text, unplayed, suggestSentence.String, facts, &out); err != nil {
				return jvNull(), err
			}
		}
		if bio.Valid {
			out.set("bio", jvStr(bio.String))
		}
		if writtenAt > 0 {
			out.set("written_at_ms", jvInt(writtenAt))
			out.set("writer", jvStr(writer))
		}
		return out, nil
	})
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

// performerTakeWithout is the take with its suggestion sentence left out
// (the suggested scene has been played since).
func performerTakeWithout(take, sentence string) string {
	if sentence == "" {
		return take
	}
	return strings.Join(strings.Fields(strings.Replace(take, sentence, "", 1)), " ")
}

// performerTakeAvailability: whether performer takes are on, and who has
// a written take (the ladder shows a Take button for them).
func performerTakeAvailability(db dbx) (bool, jVal, error) {
	enabled, err := performerTakeSettings(db)
	if err != nil || !enabled {
		return false, jvArr(), err
	}
	ids, err := stringColumn(db, `SELECT performer_id FROM performer_take WHERE take IS NOT NULL ORDER BY performer_id`)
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
