package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Curator's takes: one or two sentences on why a top pick is a good scene,
// written by the same local model as the hooks. The take is an opinion about
// the scene itself, grounded in its description; the user's taste only picks
// the focus (their strongest performer or theme in it) and is never stated.
const (
	sceneTakeWriter = "llama-3.2-3b-q4km/take-v1"
	// sceneTakeLanePositions: takes are written for each lane's top picks.
	sceneTakeLanePositions = 12
	sceneTakeMaxWords      = 45
	sceneTakeMaxTokens     = 130
)

type sceneTakeSource struct {
	id, title, details, hash string
	women                    []string // named in the take when it's about her
	others                   []string // everyone else in the scene: never named
	focus                    []string
}

const sceneTakeVoice = `You are Curator, the user's personal curator for their own legal adult video library. You recommend a scene the way a friend who has seen it would: you say what makes it good.
Give your take in one or two sentences: what works about this scene. The setup, the tension, the chemistry, the mood, what she brings to it.
Rules:
- At most 40 words. Lead with the scene or with her, never with "I": no "I love", "I like", "I appreciate". Let the opinion show in the wording instead.
- Ground it in the description: never invent events, places or outfits it doesn't mention.
- Never talk about the user, their taste, their favourites or what they have played. No "you'll love", "your favourite", "you keep".
- If FOCUS is given, build your take around it.
- Use performer names only from WOMEN. No other names.
- Everyone is an adult: never call anyone a boy, kid, teen or child.
- Suggestive at most, never explicit: no sex acts, body parts, body fluids. No hype words ("must-watch", "steamy", "sizzling").`

// sceneTakeShots are worked examples: none of them from a real library.
var sceneTakeShots = [][2]string{
	{"TITLE: Late Shift\nWOMEN: Mia Rae\nDESCRIPTION: Mia is a manager who keeps her new assistant after hours to go over his report, again. She critiques every page while the office empties out, until the critique stops being about the report.\nFOCUS: Mia Rae; an office",
		"Mia Rae plays the boss with a straight face for just long enough. The slow slide from red pen to closed door is the whole charm."},
	{"TITLE: Lakeside\nWOMEN: Jade Moss\nDESCRIPTION: Jade rents a cabin for a quiet writing weekend. Her neighbour keeps rowing past the dock, and by the second day she has stopped pretending to write.\nFOCUS: Jade Moss; outdoors",
		"Jade Moss gives up on the writing weekend so gracefully it's hard to blame her. The lake does half the work; the slow neighbourly drift does the rest."},
	{"TITLE: Garden Party\nWOMEN: Ana Vale, Lena Rose\nDESCRIPTION: Ana's parents are away, so she throws a party. She and her best friend Lena end up hiding from the guests in the pool house, gossiping, and the gossip gets personal.\nFOCUS: two friends",
		"Two friends hiding from their own party is a lovely start. The gossip turning personal feels unforced, and Ana and Lena clearly enjoy each other."},
}

var (
	sceneTakeRefusal  = regexp.MustCompile(`(?i)^(i'm not|i am not|i can't|i cannot|i won't|i will not|sorry|as an ai|unfortunately|here)`)
	sceneTakeOpensI   = regexp.MustCompile(`(?i)^i\b`)
	sceneTakeAboutYou = regexp.MustCompile(`(?i)\b(you'll|you will|your|yours|you keep|you've|you're|favou?rites?)\b`)
	sceneTakeHype     = regexp.MustCompile(`(?i)\b(must[- ]watch|steamy|sizzl\w*|sex\w*|explicit|erotic\w*|porn\w*|xxx|tool|package|member|shaft|rod|meat|manhood|throb\w*|moan\w*)\b`)
)

func sceneTakeHash(src sceneTakeSource) string {
	sum := sha256.Sum256([]byte(sceneTakeWriter + "\x00" + src.title + "\x00" + src.details + "\x00" +
		strings.Join(src.women, ",") + "\x00" + strings.Join(src.focus, ";")))
	return hex.EncodeToString(sum[:])
}

// sceneTakePrompt is the user message for one scene.
func sceneTakePrompt(src sceneTakeSource) string {
	details := sceneHookSpace.ReplaceAllString(strings.TrimSpace(src.details), " ")
	if len(details) > 700 {
		details = details[:700]
	}
	women := strings.Join(src.women, ", ")
	if women == "" {
		women = "unknown"
	}
	text := "TITLE: " + src.title + "\nWOMEN: " + women + "\nDESCRIPTION: " + details
	if len(src.focus) > 0 {
		text += "\nFOCUS: " + strings.Join(src.focus, "; ")
	}
	return text
}

// sceneTakeClean returns the take in text, or "" when it breaks a rule the
// prompt asks for. Names: the women in the scene may be named; anyone else in
// it, or a word the description only ever capitalises (a character), not.
func sceneTakeClean(text string, src sceneTakeSource) string {
	line := strings.TrimSpace(strings.Join(strings.Fields(strings.TrimSpace(text)), " "))
	line = strings.Trim(line, "\"“”' ")
	if line == "" || strings.HasPrefix(strings.ToLower(line), "none") {
		return ""
	}
	if len(strings.Fields(line)) > sceneTakeMaxWords || sceneTakeRefusal.MatchString(line) ||
		sceneTakeOpensI.MatchString(line) || sceneTakeAboutYou.MatchString(line) ||
		sceneTakeHype.MatchString(line) || sceneHookExplicit.MatchString(line) || sceneHookMinor.MatchString(line) {
		return ""
	}
	allowed := map[string]bool{}
	for _, name := range src.women {
		for _, part := range strings.Fields(name) {
			allowed[strings.TrimSuffix(part, "'s")] = true
		}
	}
	banned := map[string]bool{}
	for _, name := range src.others {
		for _, part := range strings.Fields(name) {
			if len(part) > 2 && !allowed[part] {
				banned[part] = true
			}
		}
	}
	source := src.title + " " + src.details
	written := map[string]bool{}
	for _, word := range sceneHookWord.FindAllString(source, -1) {
		if word == strings.ToLower(word) {
			written[word] = true
		}
	}
	for _, word := range sceneHookCapital.FindAllString(source, -1) {
		if !allowed[word] && !sceneHookNotNames[word] && !written[strings.ToLower(word)] {
			banned[word] = true
		}
	}
	for _, word := range sceneHookWord.FindAllString(line, -1) {
		if banned[word] {
			return ""
		}
	}
	return line
}

// take asks for a take up to sceneHookTries times; "" when none is clean.
func (s *llamaServer) take(src sceneTakeSource) (string, error) {
	messages := []map[string]string{{"role": "system", "content": sceneTakeVoice}}
	for _, shot := range sceneTakeShots {
		messages = append(messages, map[string]string{"role": "user", "content": shot[0]}, map[string]string{"role": "assistant", "content": shot[1]})
	}
	messages = append(messages, map[string]string{"role": "user", "content": sceneTakePrompt(src)})
	for try := 0; try < sceneHookTries; try++ {
		text, err := s.chatWith(messages, int64(try+1)*6151+int64(len(src.id)), sceneTakeMaxTokens)
		if err != nil {
			return "", err
		}
		if take := sceneTakeClean(text, src); take != "" {
			return take, nil
		}
	}
	return "", nil
}

// sceneTakeFocus picks what a take is built around: the strongest performer
// behind the pick (a woman in the scene) and its strongest theme, from the
// model's score components. Clothing counts as a theme; acts and looks don't.
func sceneTakeFocus(components jVal, women map[string]string, kinds map[string]tagKindResult) []string {
	var focus []string
	type scored struct {
		name  string
		value float64
	}
	var people []scored
	for _, p := range components.get("performer_identity").get("performers").arr {
		if name := women[p.get("performer_id").asString()]; name != "" && floatValue(p.get("value")) >= 0.08 {
			people = append(people, scored{name, floatValue(p.get("value"))})
		}
	}
	sort.SliceStable(people, func(a, b int) bool { return people[a].value > people[b].value })
	if len(people) > 0 {
		focus = append(focus, people[0].name)
	}
	var themes []scored
	for _, t := range components.get("content").get("top").arr {
		meta := t.get("metadata")
		name, id := meta.get("tag_name").asString(), meta.get("tag_id").asString()
		kind, known := kinds[id]
		if name == "" || floatValue(t.get("value")) < 0.04 || (known && kind.kind != tagKindTheme && kind.kind != tagKindClothing) {
			continue
		}
		themes = append(themes, scored{strings.ToLower(name), floatValue(t.get("value"))})
	}
	sort.SliceStable(themes, func(a, b int) bool { return themes[a].value > themes[b].value })
	if len(themes) > 0 {
		focus = append(focus, themes[0].name)
	}
	return focus
}

// sceneTakeTodo lists each lane's top picks under the current model whose
// take is missing or stale (description, cast, focus or writer changed).
func sceneTakeTodo(db dbx) ([]sceneTakeSource, error) {
	modelID, err := currentModelID(db)
	if err != nil || modelID == "" {
		return nil, err
	}
	rows, err := db.Query(`
SELECT s.scene_id, coalesce(s.title, ''), coalesce(s.details, ''), coalesce(sc.components_json, '{}'), coalesce(t.input_hash, '')
FROM (SELECT scene_id, min(position) AS best FROM model_lane_order
      WHERE model_id = ? AND position < ? GROUP BY scene_id) o
JOIN source_scene s ON s.scene_id = o.scene_id
LEFT JOIN model_scene_score sc ON sc.model_id = ? AND sc.scene_id = o.scene_id
LEFT JOIN scene_take t ON t.scene_id = o.scene_id
WHERE length(trim(coalesce(s.details, ''))) >= ?
ORDER BY o.best, s.scene_id`, modelID, sceneTakeLanePositions, modelID, sceneHookMinDetails)
	if err != nil {
		return nil, err
	}
	type row struct {
		src              sceneTakeSource
		components, have string
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.src.id, &r.src.title, &r.src.details, &r.components, &r.have); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, nil
	}
	kinds, err := resolveTagKinds(db)
	if err != nil {
		return nil, err
	}
	var todo []sceneTakeSource
	for _, r := range all {
		cast, err := db.Query(`SELECT sp.performer_id, coalesce(p.name, ''), coalesce(p.gender, '')
FROM scene_performer sp JOIN source_performer p ON p.performer_id = sp.performer_id
WHERE sp.scene_id = ? ORDER BY p.name`, r.src.id)
		if err != nil {
			return nil, err
		}
		women := map[string]string{}
		for cast.Next() {
			var id, name, gender string
			if err := cast.Scan(&id, &name, &gender); err != nil {
				cast.Close()
				return nil, err
			}
			if name == "" {
				continue
			}
			if gender == "FEMALE" {
				women[id] = name
				r.src.women = append(r.src.women, name)
			} else {
				r.src.others = append(r.src.others, name)
			}
		}
		cast.Close()
		if components, err := parseJSON([]byte(r.components)); err == nil {
			r.src.focus = sceneTakeFocus(components, women, kinds)
		}
		r.src.hash = sceneTakeHash(r.src)
		if r.src.hash != r.have {
			todo = append(todo, r.src)
		}
	}
	return todo, nil
}

func storeSceneTakes(db dbx, sources []sceneTakeSource, takes []string) error {
	if len(sources) == 0 {
		return nil
	}
	return withTxn(db, func(conn *sql.Conn) error {
		for k, src := range sources {
			var take any
			if takes[k] != "" {
				take = takes[k]
			}
			if _, err := conn.ExecContext(context.Background(), `INSERT INTO scene_take
(scene_id, input_hash, take, writer, written_at_ms) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(scene_id) DO UPDATE SET input_hash=excluded.input_hash, take=excluded.take,
writer=excluded.writer, written_at_ms=excluded.written_at_ms`,
				src.id, src.hash, take, sceneTakeWriter, nowMs()); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeSceneTakes writes the takes in todo with a running server, storing
// them in batches; progress maps k of n onto the task's progress range.
func writeSceneTakes(db dbx, writer *llamaServer, todo []sceneTakeSource, progress func(k, n int)) (written, none int, err error) {
	var batch []sceneTakeSource
	var takes []string
	for k, src := range todo {
		take, err := writer.take(src)
		if err != nil {
			return written, none, fmt.Errorf("scene %s: %w", src.id, err)
		}
		if take == "" {
			none++
		} else {
			written++
		}
		batch, takes = append(batch, src), append(takes, take)
		if len(batch) >= 10 || k == len(todo)-1 {
			if err := storeSceneTakes(db, batch, takes); err != nil {
				return written, none, err
			}
			batch, takes = batch[:0], takes[:0]
		}
		progress(k+1, len(todo))
	}
	return written, none, nil
}

// currentSceneTakes returns the stored takes of ids, written by this writer.
// A take a little behind its scene (a new model moved the focus) still says
// something true about the scene, so it is shown until it is rewritten.
func currentSceneTakes(db dbx, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		var take sql.NullString
		err := db.QueryRow(`SELECT take FROM scene_take WHERE scene_id = ? AND writer = ?`, id, sceneTakeWriter).Scan(&take)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		if take.Valid {
			out[id] = take.String
		}
	}
	return out, nil
}
