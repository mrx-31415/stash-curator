package main

import (
	"database/sql"
	"regexp"
	"strings"
)

// How a stored take is shown: paragraphs whose scene titles and co-stars are
// links, the scenes it names, and its suggestion set apart. All of it is read
// from the plain text when the card loads, so the model writes nothing extra
// and older takes get it too.

const (
	performerTakeLeadMax      = 180 // a longer first sentence isn't set as a lead
	performerTakeParagraphMin = 220 // a paragraph this long may end
	performerTakeLeftover     = 80  // unless less than this would follow
)

var (
	performerTakeQuoted = regexp.MustCompile(`"([^"]+)"|“([^”]+)”|\*+([^*]+)\*+`)
	performerTakePlain  = strings.NewReplacer("’", "'", "‘", "'", "“", "\"", "”", "\"")
)

type performerTakeLink struct {
	id, name string
	plays    int64
	seconds  float64
}

// performerTakePart is a run of text; kind is "" (plain), "em" (stressed by
// the model), "self" (her name), "scene" or "performer" (a link to id).
type performerTakePart struct{ kind, text, id string }

type performerTakeLinks struct {
	name      string
	scenes    []performerTakeLink // her scenes, most played first
	costars   []performerTakeLink
	named     bool     // her name has been set off once
	mentioned []string // scene ids in reading order
}

func loadPerformerTakeLinks(db dbx, id string) (*performerTakeLinks, error) {
	links := &performerTakeLinks{}
	if err := db.QueryRow(`SELECT coalesce(name, '') FROM source_performer WHERE performer_id = ?`, id).Scan(&links.name); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	rows, err := db.Query(`SELECT s.scene_id, coalesce(s.title, ''), coalesce(c.play_count, 0),
coalesce((SELECT max(f.duration_seconds) FROM source_file f WHERE f.scene_id = s.scene_id), 0)
FROM scene_performer sp JOIN source_scene s ON s.scene_id = sp.scene_id
LEFT JOIN counted_scene_play c ON c.scene_id = s.scene_id
WHERE sp.performer_id = ? ORDER BY 3 DESC, s.scene_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s performerTakeLink
		if err := rows.Scan(&s.id, &s.name, &s.plays, &s.seconds); err != nil {
			return nil, err
		}
		links.scenes = append(links.scenes, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	cast, err := db.Query(`SELECT DISTINCT p.performer_id, p.name FROM scene_performer a
JOIN scene_performer b ON b.scene_id = a.scene_id AND b.performer_id <> a.performer_id
JOIN source_performer p ON p.performer_id = b.performer_id
WHERE a.performer_id = ? AND p.name LIKE '% %' ORDER BY length(p.name) DESC, p.performer_id`, id)
	if err != nil {
		return nil, err
	}
	defer cast.Close()
	for cast.Next() {
		var p performerTakeLink
		if err := cast.Scan(&p.id, &p.name); err != nil {
			return nil, err
		}
		links.costars = append(links.costars, p)
	}
	return links, cast.Err()
}

// scene finds the scene a quoted title means: the exact title first, then one
// it shortens, then the only one that contains it. first (the suggested scene)
// wins between equals.
func (l *performerTakeLinks) scene(quoted, first string) *performerTakeLink {
	key := strings.ToLower(strings.Trim(performerTakePlain.Replace(quoted), " .,!?…"))
	if key == "" {
		return nil
	}
	var exact, short, within *performerTakeLink
	holding := 0
	for k := range l.scenes {
		s := &l.scenes[k]
		title := strings.ToLower(strings.Trim(performerTakePlain.Replace(s.name), " .,!?…"))
		if title == key && (exact == nil || s.id == first) {
			exact = s
		}
		if len(key) >= 6 && strings.HasPrefix(title, key) && !isWordByte(title[min(len(key), len(title)-1)]) && (short == nil || s.id == first) {
			short = s
		}
		if len(key) >= 10 && wordContains(title, key) {
			within, holding = s, holding+1
		}
	}
	switch {
	case exact != nil:
		return exact
	case short != nil:
		return short
	case holding == 1:
		return within
	}
	return nil
}

// parts splits a paragraph into runs. A linked title loses its quotation
// marks, and punctuation that isn't the title's own moves out of the link.
func (l *performerTakeLinks) parts(text, first string) []performerTakePart {
	var out []performerTakePart
	at := 0
	for _, m := range performerTakeQuoted.FindAllStringSubmatchIndex(text, -1) {
		from, to := max(m[2], m[4], m[6]), max(m[3], m[5], m[7])
		scene := l.scene(text[from:to], first)
		if scene == nil {
			if m[6] >= 0 {
				out = append(append(out, l.names(text[at:m[0]])...), performerTakePart{"em", text[from:to], ""})
				at = m[1]
			}
			continue
		}
		title, after := text[from:to], ""
		if cut := strings.TrimRight(title, ",."); cut != title && !strings.HasSuffix(scene.name, title[len(cut):]) {
			title, after = cut, title[len(cut):]
		}
		out = append(out, l.names(text[at:m[0]])...)
		out = append(out, performerTakePart{"scene", title, scene.id})
		if after != "" {
			out = append(out, performerTakePart{"", after, ""})
		}
		l.mention(scene.id)
		at = m[1]
	}
	return append(out, l.names(text[at:])...)
}

func (l *performerTakeLinks) mention(id string) {
	for _, seen := range l.mentioned {
		if seen == id {
			return
		}
	}
	l.mentioned = append(l.mentioned, id)
}

// names sets off her own name once and links co-stars.
func (l *performerTakeLinks) names(text string) []performerTakePart {
	if text == "" {
		return nil
	}
	if !l.named && l.name != "" {
		if k := wordIndex(text, l.name); k >= 0 {
			l.named = true
			out := append(l.names(text[:k]), performerTakePart{"self", l.name, ""})
			return append(out, l.names(text[k+len(l.name):])...)
		}
	}
	for _, p := range l.costars {
		if k := wordIndex(text, p.name); k >= 0 {
			out := append(l.names(text[:k]), performerTakePart{"performer", p.name, p.id})
			return append(out, l.names(text[k+len(p.name):])...)
		}
	}
	return []performerTakePart{{"", text, ""}}
}

// performerTakeWhole is the take's sentences, keeping a title with its own
// full stop or question mark in one piece.
func performerTakeWhole(text string) []string {
	var out []string
	open := ""
	for _, sentence := range performerTakeSentences(text) {
		if open != "" {
			sentence = open + " " + sentence
		}
		if strings.Count(sentence, `"`)%2 == 1 || strings.Count(sentence, "“") > strings.Count(sentence, "”") {
			open = sentence
			continue
		}
		out, open = append(out, sentence), ""
	}
	if open != "" {
		out = append(out, open)
	}
	return out
}

// performerTakeParagraphs: the opening sentence on its own, then the rest in
// paragraphs of at least two sentences.
func performerTakeParagraphs(text string) (lead string, rest []string) {
	sentences := performerTakeWhole(text)
	if len(sentences) > 1 && len(sentences[0]) <= performerTakeLeadMax {
		lead, sentences = sentences[0], sentences[1:]
	}
	var now []string
	for k, sentence := range sentences {
		now = append(now, sentence)
		paragraph := strings.Join(now, " ")
		// A question stays with its answer, and no short line is left over.
		full := len(now) > 1 && len(paragraph) >= performerTakeParagraphMin && !strings.HasSuffix(sentence, "?") &&
			len(strings.Join(sentences[k+1:], " ")) >= performerTakeLeftover
		if full || k == len(sentences)-1 {
			rest, now = append(rest, paragraph), nil
		}
	}
	return lead, rest
}

// performerTakeLayout adds how the take is shown to out. suggestID is the
// suggested scene while it's still unplayed; suggest is the take's text on it.
func performerTakeLayout(db dbx, id, take, suggestID, suggest, facts string, out *jVal) error {
	links, err := loadPerformerTakeLinks(db, id)
	if err != nil {
		return err
	}
	body, apart := take, ""
	if suggestID != "" && suggest != "" {
		if rest, ok := strings.CutSuffix(take, suggest); ok && strings.TrimSpace(rest) != "" {
			body, apart = strings.TrimSpace(rest), suggest
		}
	}
	toParts := func(text string) jVal {
		list := jvArr()
		for _, p := range links.parts(text, suggestID) {
			part := jvObj(jvKey("text", jvStr(p.text)))
			if p.kind != "" {
				part.set("kind", jvStr(p.kind))
			}
			if p.id != "" {
				part.set("id", jvStr(p.id))
			}
			list.arr = append(list.arr, part)
		}
		return list
	}
	card := func(s performerTakeLink) jVal {
		scene := jvObj(jvKey("scene_id", jvStr(s.id)), jvKey("title", jvStr(s.name)), jvKey("plays", jvInt(s.plays)))
		if s.seconds > 0 {
			scene.set("seconds", jvInt(int64(s.seconds)))
		}
		return scene
	}
	layout := jvObj()
	lead, rest := performerTakeParagraphs(body)
	if lead != "" {
		layout.set("lead", toParts(lead))
	}
	paragraphs := jvArr()
	for _, text := range rest {
		paragraphs.arr = append(paragraphs.arr, toParts(text))
	}
	layout.set("paragraphs", paragraphs)
	byID := map[string]performerTakeLink{}
	for _, s := range links.scenes {
		byID[s.id] = s
	}
	scenes := jvArr()
	for _, sceneID := range links.mentioned {
		if sceneID != suggestID {
			scenes.arr = append(scenes.arr, card(byID[sceneID]))
		}
	}
	layout.set("scenes", scenes)
	if s, ok := byID[suggestID]; ok {
		suggestion := card(s)
		if apart != "" {
			suggestion.set("parts", toParts(apart))
		}
		layout.set("suggestion", suggestion)
	}
	themes, err := performerTakeThemes(db, facts)
	if err != nil {
		return err
	}
	layout.set("themes", themes)
	out.set("layout", layout)
	return nil
}

// performerTakeThemes: the tags the take was told her scenes lean on.
func performerTakeThemes(db dbx, facts string) (jVal, error) {
	themes := jvArr()
	for _, line := range strings.Split(facts, "\n") {
		names, ok := strings.CutPrefix(line, "- Her scenes lean on: ")
		if !ok {
			continue
		}
		for _, name := range firstN(strings.Split(names, ", "), 4) {
			var tag string
			err := db.QueryRow(`SELECT tag_id FROM source_tag WHERE name = ? ORDER BY tag_id LIMIT 1`, name).Scan(&tag)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return themes, err
			}
			themes.arr = append(themes.arr, jvObj(jvKey("tag_id", jvStr(tag)), jvKey("name", jvStr(name))))
		}
	}
	return themes, nil
}
