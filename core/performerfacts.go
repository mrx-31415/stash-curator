package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// "Did you know" facts: short things worth knowing about a performer as a
// person (an earlier job, a story from a shoot), picked by the local model
// from her ThePornDB biography. Most of such a biography is advertising, so
// the model only chooses and shortens; code keeps private and explicit
// sentences from it, and drops any fact whose words aren't in the text. Each
// fact is stored with the sentence it came from and shown with its source.
// Opt-in on its own: it asks ThePornDB about the performers it writes for.
const (
	performerFactAsk    = 5 // the model may offer this many
	performerFactShow   = 3 // the best of them are kept
	performerFactTokens = 450
	// performerFactLong: sentences in a biography worth a second reading.
	performerFactLong = 8
	// performerFactBioMax: a longer biography is cut, to fit the context.
	performerFactBioMax = 7000
)

const performerFactVoice = `You pick facts about a performer from a numbered biography, for a "Did you know" box.
Go through the sentences one by one and keep those that tell something about her as a person:
1. a job, training or studies she had before, or has on the side
2. a story: something that happened on a shoot, something she did, a dispute, a dare
3. a skill, sport, hobby, or an odd favourite (a film, a food, a car)
4. something funny or telling she said herself
5. a major award or hall of fame she was given (not a nomination)
Never keep: praise, looks, body, sex, what she likes in bed, jokes by the writer, popularity, followers, numbers of scenes or covers, studios and sites she worked for, when she started, birthplace, birthday.
Give up to 5 facts, jobs and stories first. For each: the number of the sentence, and the fact retold in one short plain sentence that starts with "She" and adds nothing. Drop the writer's praise words. If neighbouring sentences tell one story, retell it as one fact. If she is answering a question, retell both in one sentence with her words in quotes.
If no sentence qualifies, give an empty list.`

const performerFactAgain = `Look again, above all at questions she answers herself, earlier jobs and stories. Give the best two or three. If it really is all praise and advertising, give an empty list.`

// performerFactExamples are worked examples about made-up performers.
var performerFactExamples = [][2]string{
	{"Performer: Dana Cruz\n1. Dana Cruz is a stunning redhead who will leave you speechless.\n2. Before this bombshell joined the business she spent four years driving an ambulance in Ohio, but the pay was bad.\n3. She has worked with all the top studios.\n4. She says her strangest day at work was a pirate film.\n5. The set caught fire, and she was the one who found the extinguisher.\n6. Her fans can't get enough of her.\n7. Best advice you ever got? Never lend your car to a drummer.",
		`{"facts": [{"n": 2, "fact": "She drove an ambulance in Ohio for four years before this."}, {"n": 4, "fact": "She says her strangest day at work was a pirate film: the set caught fire, and she was the one who found the extinguisher."}, {"n": 7, "fact": "Asked for the best advice she ever got, she said: \"Never lend your car to a drummer.\""}]}`},
	{"Performer: Ivy Marsh\n1. Ivy Marsh is a gorgeous blonde with a smile to die for.\n2. She started in 2016 and has been in more than 100 scenes.\n3. She is always eager to please, and it shows.",
		`{"facts": []}`},
	{"Performer: Kaia Rose\n1. A former swimmer and piano tuner, this brunette beauty is a dream come true!\n2. Kaia was nominated for two awards in 2019.\n3. Don't miss her in the videos below!",
		`{"facts": [{"n": 1, "fact": "She used to be a swimmer and a piano tuner."}]}`},
}

var performerFactSchema = json.RawMessage(fmt.Sprintf(`{"type": "object", "properties": {"facts": {"type": "array", "maxItems": %d, "items": {
"type": "object", "properties": {"n": {"type": "integer"}, "fact": {"type": "string", "maxLength": 260}}, "required": ["n", "fact"]}}}, "required": ["facts"]}`, performerFactAsk))

var (
	// Her private life: legal name, family, partners, health, faith, and
	// anything about her youth. Never shown, so never given to the model.
	performerFactPrivate  = regexp.MustCompile(`(?i:\b(real name|birth name|legal name|née|husband|wife|married|marriage|divorc\w*|boyfriend|girlfriend|fianc\w*|partner|relationship|swing(?:er|ers|ing)|mother|father|mom and|dad|parents?|sisters?|brothers?|daughters?|sons?|family|families|pregnan\w*|virgin\w*|cherry|lost her|abus\w*|rape\w*|addict\w*|rehab|suicid\w*|cancer|illness|arrest\w*|prison|diagnos\w*|religio\w*|high school|school days|at (?:the )?age (?:of )?(?:1[0-7]|[1-9])|(?:1[0-7]) years old)\b)|\b[Bb]orn (?:as )?[A-Z]\w+ [A-Z]`)
	performerFactExplicit = regexp.MustCompile(`(?i)\b(cocks?|puss(?:y|ies)|cum\w*|anal|ass(?:es|hole)?|fuck\w*|sluts?|whore\w*|tits?|titties|boobs?|breasts?|blow ?jobs?|creampies?|facials?|orgasm\w*|masturbat\w*|org(?:y|ies)|threesomes?|gang ?bang\w*|dildos?|vibrators?|sex toys?|nipples?|clit\w*|dicks?|penis|booty|butt|deepthroat\w*|squirt\w*|horny|nymph\w*|bdsm|oral|holes?|splooge|\d{2}[a-h]{1,3})\b`)
	// What a fact itself mustn't be about, or sound like.
	performerFactDull = regexp.MustCompile(`(?i)\b(sexual\w*|kink\w*|lovemaking|lesbian|hardcore|softcore|naughty|seduc\w*|gorgeous|stunning|busty|sexy|sexiest|hottest|hottie|bombshell|beautiful|babe|curv\w*|piercings?|tattoo\w*|inked|followers|fans|tweets?|social media|instagram|nominat\w*|nominee)\b`)
	// Facts shown first, and last.
	performerFactFirst = regexp.MustCompile(`(?i)\b(work(?:ed|s|ing)? as|jobs?|studied|studying|degree|graduat\w*|former(?:ly)?|used to|trained|career|serv(?:ed|ing)|taught|teacher|sued|dare|daring|shoot|shot|set|once)\b`)
	performerFactLast  = regexp.MustCompile(`(?i)\b(awards?|hall of fame|favou?rites?|likes|loves|enjoys|gym|fit)\b`)

	performerFactGlued = regexp.MustCompile(`([a-z0-9)"”][.!?])([A-Z])`)
	performerFactSplit = regexp.MustCompile(`([.!?]["”)]?)\s+(["“]?[A-Z])`)
	performerFactWord  = regexp.MustCompile(`[\p{L}\p{N}]+`)
	performerFactDigit = regexp.MustCompile(`\d+`)
	performerFactStem  = regexp.MustCompile(`(ing|ied|ies|ed|es|s|e|y)$`)
)

// Words a retelling may add without adding a claim.
var performerFactStop = func() map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(`a an the and or but so to of in on at for from with by as is are was were be been being has have had do does
did she her hers herself it its that this these those who which when where while before after then also one once not no very just into out up about over
than there their they you your own still now first got get used said says say asked
work worked works working enter entered entering industry business porn adult performer career like likes love loves enjoy enjoys favorite favourite for using during`) {
		out[word] = true
	}
	return out
}()

// performerFact is one kept fact and the sentence (or two) it came from.
type performerFact struct{ text, quote string }

// performerFactSentences splits a biography into the sentences the model may
// see. Interview lines keep their question with the answer.
func performerFactSentences(bio string) []string {
	var lines []string
	if len(bio) > performerFactBioMax {
		bio = strings.ToValidUTF8(bio[:performerFactBioMax], "")
	}
	for _, line := range strings.Split(strings.ReplaceAll(bio, "\u00a0", " "), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if k := len(lines) - 1; k >= 0 && (strings.HasSuffix(lines[k], "?") && len(lines[k]) < 90 || strings.HasSuffix(lines[k], ":")) {
			lines[k] += " " + line
			continue
		}
		lines = append(lines, line)
	}
	var out []string
	for _, line := range lines {
		parts := []string{line}
		if k := strings.Index(line, "?"); k < 0 || k > 90 || len(line) > 400 {
			line = performerFactGlued.ReplaceAllString(line, "$1 $2")
			parts = strings.Split(performerFactSplit.ReplaceAllString(line, "$1\x00$2"), "\x00")
		}
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if len(part) < 25 || len(part) > 500 || performerFactPrivate.MatchString(part) ||
				performerFactExplicit.MatchString(part) || sceneHookMinor.MatchString(part) {
				continue
			}
			out = append(out, part)
		}
	}
	return out
}

func performerFactWords(text string) []string {
	var out []string
	for _, word := range performerFactWord.FindAllString(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(text)), -1) {
		if performerFactStop[word] {
			continue
		}
		if len(word) > 4 {
			word = performerFactStem.ReplaceAllString(word, "")
		}
		out = append(out, word)
	}
	return out
}

// performerFactCheck returns the part of the biography a fact rests on, or
// "" when the fact isn't fit to show: not in the text, private or dull.
func performerFactCheck(n int, fact, name string, sentences []string) string {
	if n < 1 || n > len(sentences) || performerFactPrivate.MatchString(fact) || performerFactExplicit.MatchString(fact) ||
		performerFactDull.MatchString(fact) || sceneHookMinor.MatchString(fact) || performerTakeRefusal.MatchString(fact) {
		return ""
	}
	words := performerFactWords(fact)
	if len(words) < 2 {
		return ""
	}
	missing := func(text string) int {
		have := map[string]bool{}
		for _, word := range performerFactWords(text + " " + name) {
			have[word] = true
		}
		count := 0
		for _, word := range words {
			if !have[word] {
				count++
			}
		}
		return count
	}
	quote := sentences[n-1]
	left := missing(quote)
	// A story told over two sentences rests on both.
	if n < len(sentences) && left > 0 {
		if both := quote + " " + sentences[n]; missing(both) <= left-2 {
			quote, left = both, missing(both)
		}
	}
	if left > max(1, len(words)/3) {
		return ""
	}
	for _, number := range performerFactDigit.FindAllString(fact, -1) {
		if !strings.Contains(quote, number) {
			return ""
		}
	}
	return quote
}

// performerFactPick keeps the best of what the model offered: jobs and
// stories first, awards and favourites last.
func performerFactPick(answer, name string, sentences []string) []performerFact {
	var offered struct {
		Facts []struct {
			N    int    `json:"n"`
			Fact string `json:"fact"`
		} `json:"facts"`
	}
	if json.Unmarshal([]byte(answer), &offered) != nil {
		return nil
	}
	rank := func(text string) int {
		switch {
		case performerFactFirst.MatchString(text) && !strings.Contains(strings.ToLower(text), "award"):
			return 0
		case performerFactLast.MatchString(text):
			return 2
		}
		return 1
	}
	var facts []performerFact
	seen := map[string]bool{}
	for _, item := range offered.Facts {
		text := strings.Join(strings.Fields(item.Fact), " ")
		quote := performerFactCheck(item.N, text, name, sentences)
		if quote == "" || seen[quote] {
			continue
		}
		seen[quote] = true
		facts = append(facts, performerFact{text, quote})
	}
	sort.SliceStable(facts, func(a, b int) bool { return rank(facts[a].text) < rank(facts[b].text) })
	return facts[:min(len(facts), performerFactShow)]
}

func (s *llamaServer) performerFacts(src performerTakeSource) ([]performerFact, error) {
	sentences := performerFactSentences(src.tpdbBio)
	if len(sentences) == 0 {
		return nil, nil
	}
	messages := []map[string]string{{"role": "system", "content": performerFactVoice}}
	for _, example := range performerFactExamples {
		messages = append(messages, map[string]string{"role": "user", "content": example[0]},
			map[string]string{"role": "assistant", "content": example[1]})
	}
	var ask strings.Builder
	ask.WriteString("Performer: " + src.name)
	for k, sentence := range sentences {
		fmt.Fprintf(&ask, "\n%d. %s", k+1, sentence)
	}
	messages = append(messages, map[string]string{"role": "user", "content": ask.String()})
	for try := 0; ; try++ {
		answer, err := s.complete(map[string]any{
			"messages": messages, "temperature": 0.2, "max_tokens": performerFactTokens, "seed": 1,
			"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "facts", "schema": performerFactSchema}},
		})
		if err != nil {
			return nil, err
		}
		if facts := performerFactPick(answer, src.name, sentences); len(facts) > 0 || try > 0 || len(sentences) < performerFactLong {
			return facts, nil
		}
		// A long biography that gives nothing is read once more: the model
		// tends to give up early on interviews.
		messages = append(messages, map[string]string{"role": "assistant", "content": answer},
			map[string]string{"role": "user", "content": performerFactAgain})
	}
}

// performerFactSettings: facts are part of performer takes, with a switch of
// their own because they ask ThePornDB.
func performerFactSettings(db dbx) (bool, error) {
	if enabled, err := performerTakeSettings(db); err != nil || !enabled {
		return false, err
	}
	config, err := sidecarConfig(db)
	if err != nil {
		return false, err
	}
	return config.get("config").get("performer_facts").truthy(), nil
}

// performerTakeWriterNow is what current notes are marked with, so turning
// facts on brings everyone's notes up again.
func performerTakeWriterNow(facts bool) string {
	if facts {
		return performerTakeWriter + "+facts"
	}
	return performerTakeWriter
}

// performerFactClient is a client for the ThePornDB connection set up in
// Stash, or nil without one. It needn't be the Stash-box Curator uses.
func performerFactClient(base string, headers map[string]string) (*tpdbClient, error) {
	data, err := graphqlQuery(base, headers, stashBoxesQuery, jvNull())
	if err != nil {
		return nil, err
	}
	for _, box := range data.get("configuration").get("general").get("stashBoxes").arr {
		if endpoint := box.get("endpoint").asString(); isThePornDB(endpoint) && box.get("api_key").truthy() {
			return newTPDBClient(endpoint, box.get("api_key").asString()), nil
		}
	}
	return nil, nil
}

func performerFactSource(tpdbID string) string {
	return "https://theporndb.net/performers/" + url.PathEscape(tpdbID)
}

// readPerformerBiographies fills in the ThePornDB biographies of todo.
func readPerformerBiographies(client *tpdbClient, todo []performerTakeSource) {
	failed := 0
	for k := range todo {
		src := &todo[k]
		if src.tpdbID == "" {
			continue
		}
		// Not client.detail: its cache keeps identities without the biography.
		found, err := client.get("/performers/"+url.PathEscape(src.tpdbID), nil, true)
		if err != nil {
			src.tpdbFailed = true
			if failed++; failed == 1 {
				warnLog(fmt.Sprintf("Could not read a performer biography: %v", err))
			}
			continue
		}
		src.tpdbBio = strings.TrimSpace(found.get("data").get("bio").asString())
	}
}

// addPerformerBiographies reads the biographies for a batch. Whoever's
// couldn't be read waits for a later batch, unless she has no notes at all.
func addPerformerBiographies(db dbx, base string, headers map[string]string, todo []performerTakeSource) ([]performerTakeSource, error) {
	client, err := performerFactClient(base, headers)
	if err != nil {
		return nil, err
	}
	if client == nil {
		infoLog("No \"Did you know\" facts: ThePornDB isn't set up as a Stash-box in Stash")
		for k := range todo {
			todo[k].tpdbFailed = true
		}
	} else {
		readPerformerBiographies(client, todo)
	}
	var out []performerTakeSource
	for _, src := range todo {
		if src.tpdbFailed && !src.requested {
			written, err := scanExists(db, `SELECT 1 FROM performer_take WHERE performer_id = ? AND written_at_ms > 0`, src.id)
			if err != nil {
				return nil, err
			}
			if written {
				continue
			}
		}
		out = append(out, src)
	}
	return out, nil
}

// storePerformerFacts replaces her facts; hidden ones stay hidden, and what
// was hidden isn't offered again.
func storePerformerFacts(conn *sql.Conn, src performerTakeSource, facts []performerFact) error {
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `DELETE FROM performer_fact WHERE performer_id = ? AND hidden_at_ms IS NULL`, src.id); err != nil {
		return err
	}
	for k, fact := range facts {
		if _, err := conn.ExecContext(ctx, `INSERT INTO performer_fact (performer_id, position, fact, quote, source_url, written_at_ms)
VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(performer_id, quote) DO NOTHING`,
			src.id, k, fact.text, fact.quote, performerFactSource(src.tpdbID), nowMs()); err != nil {
			return err
		}
	}
	return nil
}

func performerFactList(db dbx, id string) (jVal, error) {
	out := jvArr()
	rows, err := db.Query(`SELECT fact_id, fact, quote, source_url FROM performer_fact
WHERE performer_id = ? AND hidden_at_ms IS NULL ORDER BY position, fact_id`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var factID int64
		var fact, quote, source string
		if err := rows.Scan(&factID, &fact, &quote, &source); err != nil {
			return out, err
		}
		out.arr = append(out.arr, jvObj(jvKey("fact_id", jvInt(factID)), jvKey("fact", jvStr(fact)),
			jvKey("quote", jvStr(quote)), jvKey("source_url", jvStr(source))))
	}
	return out, rows.Err()
}

// opHidePerformerFact hides one fact for good ("Not interesting"), or brings
// it back (undo).
func opHidePerformerFact(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "hide_performer_fact", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		return hidePerformerFact(db, payload.get("args"))
	})
}

func hidePerformerFact(db dbx, args jVal) (jVal, error) {
	factID := pythonInt(args.get("fact_id"))
	if factID <= 0 {
		return jvNull(), errors.New("fact_id is required")
	}
	hidden := !args.get("undo").truthy()
	var at any
	if hidden {
		at = nowMs()
	}
	result, err := db.Exec(`UPDATE performer_fact SET hidden_at_ms = ? WHERE fact_id = ?`, at, factID)
	if err != nil {
		return jvNull(), err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return jvNull(), errors.Join(fmt.Errorf("unknown fact %d", factID), err)
	}
	return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("fact_id", jvInt(factID)), jvKey("hidden", jvBool(hidden))), nil
}
