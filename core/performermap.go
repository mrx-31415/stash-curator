// Performer map: women in the library placed by how they look (their Stash
// attributes, with body shape worked out from the raw measurements) and by
// the kind of scenes they are in (the mean theme vector of their scenes, the
// same vectors the taste map islands use). Groups are Louvain communities of
// the nearest-neighbour graph and the layout is the same t-SNE as for scenes.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// perfMapResolution sets how finely Louvain splits performers into groups.
var perfMapResolution = 2.0

// perfMapMinGroup is the smallest group; smaller communities are open sea.
var perfMapMinGroup = 12

const (
	perfMapTuned         = 1136 // performers the resolution and group size were tuned on
	perfMapMinGroupFloor = 6
	perfMapMinScenes     = 3
	perfMapThemeWeight   = 0.3 // scene type next to looks (each part unit length)

	perfMapLooksShare    = 0.6 // a looks word names a group most of it has
	perfMapThemeShare    = 0.3 // a tag is one of a performer's themes on this share of her scenes
	perfMapLookWords     = 3   // look words in a group name
	perfMapThemeWords    = 1   // theme words in a group name
	perfMapSpareShare    = 0.5 // a look word that tells two same-named groups apart
	perfMapMeasuredZ     = 0.4 // a group this far from average (in SDs) is named for it
	perfMapMeasuredScore = 1.0 // measured words against word lift when naming
)

// A look is one attribute value in plain words, with its kind for the panel.
type perfLook struct{ kind, word string }

// How much each kind of look counts when naming groups: body first,
// colouring last.
var perfNameWeight = map[string]float32{
	"shape": 1.5, "cup": 1.2, "ethnicity": 1.2, "waist": 1, "height": 1, "age": 1,
	"breasts": 1, "hair": 0.5, "tattoos": 0.3, "eyes": 0.2,
}

// How much each kind of look counts when placing performers. Body, age and
// height are numbers (perfNumbers), so their words only name groups.
var perfLookWeight = map[string]float32{
	"ethnicity": 2, "breasts": 2, "hair": 0.6, "tattoos": 0.4, "eyes": 0.2,
}

// Measured looks, placed on a sliding scale rather than in bands: each is
// standardised over the performers that have it (missing = average) and
// weighted. Bust-hip balance and waist-hip ratio together give body shape.
const (
	perfNumAge = iota
	perfNumHeight
	perfNumCup
	perfNumWaist
	perfNumBustHip  // bust minus hips, inches: top- or bottom-heavy
	perfNumWaistHip // waist over hips: straight to curvy
	perfNumCount
)

var perfNumWeight = [perfNumCount]float32{1.5, 1.5, 2.4, 1.2, 2.4, 1.8}

// perfNumbers holds one performer's measured looks; has marks the known ones.
type perfNumbers struct {
	v   [perfNumCount]float64
	has [perfNumCount]bool
}

type perfMapInput struct {
	ids, names  []string
	looks       [][]perfLook
	numbers     []perfNumbers
	scenes      [][]int // indices into the island input's scenes
	fingerprint string
}

// perfMapVersion is part of the input fingerprint: bump it when the
// algorithm or its settings change so the next model update rebuilds the map.
const perfMapVersion = 3

type perfGroup struct {
	name  string
	words []string
	size  int
	mix   map[string][]perfShare // per kind of look, the most common values
}

type perfShare struct {
	word  string
	share float64
}

type perfMapResult struct {
	ids        []string
	x, y       []float64
	group      []int
	groups     []perfGroup
	vocab      []string // look words, then theme tag names
	vocabShare []float64
	words      [][]int // per performer, her vocab entries
}

func loadPerformerMapInput(db dbx, in *islandInput) (*perfMapInput, error) {
	sceneIndex := map[string]int{}
	for k, id := range in.sceneIDs {
		sceneIndex[id] = k
	}
	byPerformer := map[string][]int{}
	for k, ps := range in.performers {
		for _, p := range ps {
			byPerformer[p] = append(byPerformer[p], k)
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "v%d\x00%s\x00", perfMapVersion, in.fingerprint)
	dates := make([]time.Time, len(in.sceneIDs))
	rows, err := db.Query(`SELECT scene_id, coalesce(scene_date, '') FROM source_scene`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, date string
		if err := rows.Scan(&id, &date); err != nil {
			rows.Close()
			return nil, err
		}
		if k, ok := sceneIndex[id]; ok {
			dates[k] = parseDay(date)
			fmt.Fprintf(h, "d%s\x00%s\x00", id, date)
		}
	}
	rows.Close()
	rows, err = db.Query(`
SELECT performer_id, coalesce(name, ''), coalesce(birthdate, ''), coalesce(ethnicity, ''),
       coalesce(eye_color, ''), coalesce(hair_color, ''), coalesce(height_cm, 0),
       coalesce(measurements, ''), coalesce(augmentation, ''), coalesce(tattoos, '')
FROM source_performer WHERE gender = 'FEMALE' ORDER BY performer_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &perfMapInput{}
	for rows.Next() {
		var id, name, born, ethnicity, eyes, hair, measurements, augmentation, tattoos string
		var height int
		if err := rows.Scan(&id, &name, &born, &ethnicity, &eyes, &hair, &height, &measurements, &augmentation, &tattoos); err != nil {
			return nil, err
		}
		fmt.Fprintf(h, "p%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s\x00", id, name, born, ethnicity, eyes, hair, height, measurements, augmentation, tattoos)
		scenes := byPerformer[id]
		if len(scenes) < perfMapMinScenes {
			continue
		}
		var looks []perfLook
		var num perfNumbers
		set := func(k int, v float64) { num.v[k], num.has[k] = v, true }
		add := func(kind, word string) {
			if word != "" {
				looks = append(looks, perfLook{kind, word})
			}
		}
		if b := parseDay(born); !b.IsZero() {
			var ages []float64
			for _, k := range scenes {
				if !dates[k].IsZero() {
					ages = append(ages, dates[k].Sub(b).Hours()/24/365.25)
				}
			}
			if len(ages) > 0 {
				sort.Float64s(ages)
				add("age", ageWord(ages[len(ages)/2]))
				set(perfNumAge, ages[len(ages)/2])
			}
		}
		add("ethnicity", titleWord(ethnicity))
		if h := titleWord(hair); h != "" && h != "Various" && h != "Other" {
			add("hair", h+" hair")
		}
		if e := titleWord(eyes); e != "" {
			add("eyes", e+" eyes")
		}
		m := perfParseMeasurements(measurements)
		if m.cup != "" {
			add("cup", cupWord(m.cup))
			if c, ok := m.cupInches(); ok {
				set(perfNumCup, float64(c))
			}
		}
		switch strings.ToLower(strings.TrimSpace(augmentation)) {
		case "":
		case "natural", "no", "na":
			add("breasts", "Natural")
		default:
			add("breasts", "Enhanced")
		}
		if height > 0 {
			set(perfNumHeight, float64(height))
		}
		switch {
		case height <= 0:
		case height < 160:
			add("height", "Petite (<160)")
		case height >= 172:
			add("height", "Tall (172+)")
		default:
			add("height", "Average height")
		}
		switch t := strings.ToLower(strings.TrimSpace(tattoos)); t {
		case "":
		case "none", "no", "n/a", "na":
			add("tattoos", "No tattoos")
		default:
			add("tattoos", "Tattooed")
		}
		if shape, waist := m.figure(); shape != "" {
			add("shape", shape)
			add("waist", waist)
			set(perfNumWaist, float64(m.waist))
			set(perfNumBustHip, m.bust()-float64(m.hips))
			set(perfNumWaistHip, float64(m.waist)/float64(m.hips))
		}
		out.ids = append(out.ids, id)
		out.names = append(out.names, name)
		out.looks = append(out.looks, looks)
		out.numbers = append(out.numbers, num)
		out.scenes = append(out.scenes, scenes)
	}
	out.fingerprint = hex.EncodeToString(h.Sum(nil))[:32]
	return out, rows.Err()
}

func parseDay(s string) time.Time {
	if len(s) < 10 {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", s[:10])
	if err != nil {
		return time.Time{}
	}
	return t
}

func titleWord(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}

func ageWord(a float64) string {
	switch {
	case a < 23:
		return "Age 18–22"
	case a < 30:
		return "Age 23–29"
	case a < 40:
		return "Age 30–39"
	}
	return "Age 40+"
}

func cupWord(c string) string {
	switch c {
	case "AA", "A", "B":
		return "A–B cup"
	case "C", "D":
		return "C–D cup"
	}
	return "DD+ cup"
}

type perfMeasurements struct {
	band, waist, hips int
	cup               string
}

var perfMeasurementsPattern = regexp.MustCompile(`^\s*(\d{2})\s*([A-Za-z]{1,3})?\s*[-–/ ]\s*(\d{2})\s*[-–/ ]\s*(\d{2})\s*$`)
var perfCupPattern = regexp.MustCompile(`^\s*\d{2}\s*([A-Za-z]{1,3})`)

var perfCupInches = map[string]int{"AA": 0, "A": 1, "B": 2, "C": 3, "D": 4, "DD": 5, "E": 5, "DDD": 6, "F": 6, "G": 7, "H": 8, "I": 9, "J": 10, "K": 11}

func perfParseMeasurements(s string) perfMeasurements {
	var m perfMeasurements
	if g := perfCupPattern.FindStringSubmatch(s); g != nil {
		m.cup = strings.ToUpper(g[1])
	}
	g := perfMeasurementsPattern.FindStringSubmatch(s)
	if g == nil {
		return m
	}
	band, _ := strconv.Atoi(g[1])
	waist, _ := strconv.Atoi(g[3])
	hips, _ := strconv.Atoi(g[4])
	if waist < 20 || waist > 45 || hips < 28 || hips > 55 || band < 28 || band > 48 {
		return m
	}
	m.band, m.waist, m.hips = band, waist, hips
	return m
}

// cupInches is the cup in inches over the band (A = 1), if it is known.
func (m perfMeasurements) cupInches() (int, bool) {
	cup, ok := perfCupInches[m.cup]
	if !ok && m.cup != "" {
		cup, ok = perfCupInches[m.cup[:1]]
	}
	return cup, ok
}

// bust is the band plus half the cup (see figure); an unknown cup counts as B.
func (m perfMeasurements) bust() float64 {
	cup, ok := m.cupInches()
	if !ok {
		cup = 2
	}
	return float64(m.band) + 0.5*float64(cup)
}

// figure reads one body shape from the measurements, after the FFIT body
// shape scheme (bust, waist and hip differences in inches), and the waist as
// a stand-in for build (weight is rarely filled in). The bust is the band
// plus half the cup: the band alone calls small cups hourglass, the full cup
// calls almost everyone top-heavy. Hourglass shapes need a C cup or more;
// smaller cups with curvy hips read as bottom hourglass.
func (m perfMeasurements) figure() (string, string) {
	if m.band == 0 {
		return "", ""
	}
	cup, ok := m.cupInches()
	if !ok {
		cup = 2
	}
	bust := m.bust()
	hips, waist := float64(m.hips), float64(m.waist)
	d, bw, hw := bust-hips, bust-waist, hips-waist
	var shape string
	switch {
	case math.Abs(d) <= 1 && (bw >= 9 || hw >= 10):
		shape = "Hourglass"
	case d > 1 && d < 3.6 && bw >= 9:
		shape = "Top hourglass"
	case -d > 1 && -d < 3.6 && hw >= 10:
		shape = "Bottom hourglass"
	case d >= 3.6:
		shape = "Top-heavy"
	case -d >= 3.6:
		shape = "Pear"
	default:
		shape = "Straight"
	}
	if cup <= 2 && (shape == "Hourglass" || shape == "Top hourglass") {
		if hw >= 10 {
			shape = "Bottom hourglass"
		} else {
			shape = "Straight"
		}
	}
	w := "Average waist"
	if m.waist <= 24 {
		w = "Small waist (≤24)"
	} else if m.waist >= 28 {
		w = "Fuller waist (28+)"
	}
	return shape, w
}

// perfMapThemeWeights are the taste map's tag weights without performer
// looks: a performer's own looks are the other half of her vector already.
func perfMapThemeWeights() map[string]float32 {
	w := map[string]float32{}
	for kind, v := range islandKindWeight {
		if kind != tagKindLook {
			w[kind] = v
		}
	}
	return w
}

func buildPerformerMap(in *islandInput, pin *perfMapInput, vs *islandVectors, threads int) *perfMapResult {
	m := len(pin.ids)
	res := &perfMapResult{}
	if m < 2*perfMapMinGroupFloor || vs == nil {
		return res
	}
	// Vocabulary: look words first, then theme tags.
	lookIndex := map[perfLook]int{}
	var lookList []perfLook
	for _, ls := range pin.looks {
		for _, l := range ls {
			if _, ok := lookIndex[l]; !ok {
				lookIndex[l] = -1
				lookList = append(lookList, l)
			}
		}
	}
	sort.Slice(lookList, func(a, b int) bool {
		if lookList[a].kind != lookList[b].kind {
			return lookList[a].kind < lookList[b].kind
		}
		return lookList[a].word < lookList[b].word
	})
	for j, l := range lookList {
		lookIndex[l] = j
	}
	nL, d := len(lookList), vs.d
	// Standardise the measured looks over the performers that have them.
	var mean, sd [perfNumCount]float64
	for k := 0; k < perfNumCount; k++ {
		n, s, s2 := 0.0, 0.0, 0.0
		for _, x := range pin.numbers {
			if x.has[k] {
				n++
				s += x.v[k]
				s2 += x.v[k] * x.v[k]
			}
		}
		if n > 1 {
			mean[k] = s / n
			sd[k] = math.Sqrt(math.Max(s2/n-mean[k]*mean[k], 1e-12))
		}
	}
	row := map[int]int{} // island input scene -> placed row
	for k, i := range vs.placed {
		row[i] = k
	}
	L := nL + perfNumCount // looks: words, then measured numbers
	D := L + d
	dense := make([]float32, m*D)
	res.words = make([][]int, m)
	zs := make([]perfNumbers, m) // standardised measured looks

	for p := 0; p < m; p++ {
		v := dense[p*D : (p+1)*D]
		for _, l := range pin.looks[p] {
			v[lookIndex[l]] = perfLookWeight[l.kind]
			res.words[p] = append(res.words[p], lookIndex[l])
		}
		for k := 0; k < perfNumCount; k++ {
			if x := pin.numbers[p]; x.has[k] && sd[k] > 0 {
				z := math.Max(-3, math.Min(3, (x.v[k]-mean[k])/sd[k]))
				zs[p].v[k], zs[p].has[k] = z, true
				v[nL+k] = perfNumWeight[k] * float32(z)
			}
		}
		normalizeDense(v[:L])
		theme := v[L:]
		count := make([]int, d)
		n := 0
		for _, i := range pin.scenes[p] {
			k, ok := row[i]
			if !ok {
				continue
			}
			n++
			for j, x := range vs.X[k*d : (k+1)*d] {
				theme[j] += x
			}
			for _, j := range vs.tagsets[k] {
				count[j]++
			}
		}
		normalizeDense(theme)
		for j := range theme {
			theme[j] *= perfMapThemeWeight
		}
		normalizeDense(v)
		for j, c := range count {
			if n > 0 && float64(c) >= perfMapThemeShare*float64(n) {
				res.words[p] = append(res.words[p], nL+j)
			}
		}
	}
	sp := denseToSparse(dense, m, D, islandTrim)
	K := min(islandLayoutK, m-1)
	nbr, sim := islandKNN(dense, sp, m, D, K, threads)
	// Tuned on 1,136 performers; a smaller library gets coarser groups, as
	// for islands, or it falls apart into crumbs.
	scale := math.Min(1, math.Sqrt(float64(m)/perfMapTuned))
	resolution := math.Max(islandResolutionFloor, perfMapResolution*scale)
	minGroup := max(perfMapMinGroupFloor, int(math.Round(float64(perfMapMinGroup)*scale)))
	groups := islandCommunities(islandGraph(nbr, sim, m, K, min(islandGraphK, K)), m, resolution, minGroup)
	Y := islandTSNE(dense, m, D, nbr, sim, K, threads)
	groups = islandsOnTheMap(Y, groups, m)
	perfPureSides(pin, groups)
	res.ids, res.group = pin.ids, groups
	res.x, res.y = make([]float64, m), make([]float64, m)
	for p := 0; p < m; p++ {
		res.x[p], res.y[p] = Y[2*p], Y[2*p+1]
	}
	res.vocab = make([]string, 0, nL+d)
	for _, l := range lookList {
		res.vocab = append(res.vocab, l.word)
	}
	for _, t := range vs.keep {
		res.vocab = append(res.vocab, in.tagName[t])
	}
	res.groups, res.vocabShare = namePerformerGroups(in, vs.keep, lookList, res.words, groups, zs, mean, sd)
	return res
}

// namePerformerGroups names each group by up to two looks words most of it
// shares and up to two theme words, each by how much more common it is in the
// group than among all performers (and rarer across groups).
func namePerformerGroups(in *islandInput, keep []string, looks []perfLook, words [][]int, groups []int,
	zs []perfNumbers, mean, sd [perfNumCount]float64) ([]perfGroup, []float64) {
	nL, V, m := len(looks), len(looks)+len(keep), len(words)
	G := 0
	for _, g := range groups {
		G = max(G, g+1)
	}
	lib := make([]float64, V)
	share := make([][]float64, G)
	size := make([]int, G)
	for g := range share {
		share[g] = make([]float64, V)
	}
	for p, ws := range words {
		for _, j := range ws {
			lib[j]++
			if g := groups[p]; g >= 0 {
				share[g][j]++
			}
		}
		if g := groups[p]; g >= 0 {
			size[g]++
		}
	}
	for j := range lib {
		lib[j] /= float64(m)
	}
	prominent := make([]float64, V)
	for g := 0; g < G; g++ {
		for j := range share[g] {
			share[g][j] /= math.Max(1, float64(size[g]))
			if share[g][j] >= perfMapThemeShare {
				prominent[j]++
			}
		}
	}
	out := make([]perfGroup, G)
	lookWords, themeWords, spare := make([][]string, G), make([][]string, G), make([][]string, G)
	for g := 0; g < G; g++ {
		lift := make([]float64, V)
		order := make([]int, V)
		for j := range lift {
			order[j] = j
			if share[g][j] >= perfMapThemeShare && lib[j] > 0 {
				lift[j] = share[g][j] / lib[j] * math.Log(float64(G+1)/(1+prominent[j]))
				if j < nL {
					lift[j] *= float64(perfNameWeight[looks[j].kind])
				}
			}
		}
		sort.SliceStable(order, func(a, b int) bool { return lift[order[a]] > lift[order[b]] })
		var lw, tw []string
		var themeCand []int
		var cands []perfNameWord
		for _, j := range order[:min(12, V)] {
			if lift[j] <= 0 {
				break
			}
			if j < nL {
				// Age, height, cup and waist are named from the group's
				// average (perfMeasuredWords), not from bands.
				if share[g][j] >= perfMapSpareShare && !perfMeasuredKind[looks[j].kind] {
					cands = append(cands, perfNameWord{lift[j], looks[j].kind, looks[j].word, share[g][j] >= perfMapLooksShare})
				}
			} else if lib[j] <= perfMapThemeShare {
				themeCand = append(themeCand, j)
			}
		}
		// Measured looks: where the group sits away from the average.
		cands = append(cands, perfMeasuredWords(zs, groups, g, mean, sd)...)
		sort.SliceStable(cands, func(a, b int) bool { return cands[a].score > cands[b].score })
		usedKind := map[string]bool{}
		for _, c := range cands {
			if usedKind[c.kind] {
				continue
			}
			if c.strong && len(lw) < perfMapLookWords {
				lw = append(lw, c.word)
				usedKind[c.kind] = true
			} else {
				spare[g] = append(spare[g], c.word)
			}
		}
		// Never a tag beside one of its own parents.
		for _, j := range themeCand {
			covered := false
			for _, k := range themeCand {
				if k != j && containsString(in.ancestors(keep[k-nL]), keep[j-nL]) {
					covered = true
					break
				}
			}
			if !covered && len(tw) < perfMapThemeWords {
				tw = append(tw, in.tagName[keep[j-nL]])
			}
		}
		lookWords[g], themeWords[g] = lw, tw
		mix := map[string][]perfShare{}
		for j := 0; j < nL; j++ {
			if share[g][j] >= 0.05 {
				mix[looks[j].kind] = append(mix[looks[j].kind], perfShare{looks[j].word, share[g][j]})
			}
		}
		for k, v := range mix {
			sort.SliceStable(v, func(a, b int) bool { return v[a].share > v[b].share })
			mix[k] = v[:min(3, len(v))]
		}
		out[g] = perfGroup{size: size[g], mix: mix}
	}
	// Same-named groups each take their next telling look word, until the
	// names differ or no words are left.
	for round := 0; round < 3; round++ {
		seen := map[string][]int{}
		for g := range out {
			key := strings.Join(append(append([]string(nil), lookWords[g]...), themeWords[g]...), " · ")
			seen[key] = append(seen[key], g)
		}
		changed := false
		for _, gs := range seen {
			if len(gs) < 2 {
				continue
			}
			for _, g := range gs {
				if len(spare[g]) > 0 {
					lookWords[g] = append(lookWords[g], spare[g][0])
					spare[g] = spare[g][1:]
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	for g := range out {
		words := append(append([]string(nil), lookWords[g]...), themeWords[g]...)
		out[g].words = words
		out[g].name = strings.Join(words, " · ")
		if out[g].name == "" {
			out[g].name = "Mixed"
		}
	}
	return out, lib
}

// perfMeasuredWords describes where a group sits on each measured look, in
// words, when its average is clearly away from all performers' average.
var perfMeasuredKind = map[string]bool{"age": true, "height": true, "cup": true, "waist": true}

type perfNameWord struct {
	score      float64
	kind, word string
	strong     bool // enough to name the group on its own
}

func perfMeasuredWords(zs []perfNumbers, groups []int, g int, mean, sd [perfNumCount]float64) []perfNameWord {
	var out []perfNameWord
	for k := 0; k < perfNumCount; k++ {
		n, s := 0.0, 0.0
		for p, x := range zs {
			if groups[p] == g && x.has[k] {
				n++
				s += x.v[k]
			}
		}
		if n == 0 {
			continue
		}
		z := s / n
		if math.Abs(z) < perfMapMeasuredZ {
			continue
		}
		raw := mean[k] + z*sd[k]
		var kind, word string
		switch k {
		case perfNumAge:
			kind, word = "age", fmt.Sprintf("Age ≈%.0f", raw)
		case perfNumHeight:
			kind = "height"
			word = map[bool]string{true: "Taller", false: "Shorter"}[z > 0] + fmt.Sprintf(" (≈%.0f cm)", raw)
		case perfNumCup:
			kind, word = "cup", map[bool]string{true: "Big bust", false: "Small bust"}[z > 0]
		case perfNumWaist:
			kind, word = "waist", map[bool]string{true: "Fuller waist", false: "Slim waist"}[z > 0]
		case perfNumBustHip:
			kind, word = "shape", map[bool]string{true: "Top-heavy", false: "Bottom-heavy"}[z > 0]
		case perfNumWaistHip:
			kind, word = "shape", map[bool]string{true: "Straight", false: "Curvy"}[z > 0]
		}
		out = append(out, perfNameWord{math.Abs(z) * float64(perfNumWeight[k]) * perfMapMeasuredScore, kind, word, true})
	}
	return out
}

// perfPureSides keeps natural and enhanced apart: the extra weight on the
// look already sorts them, and the odd performer on a group's minority side
// goes to the open sea rather than muddying the group.
func perfPureSides(pin *perfMapInput, groups []int) {
	side := func(p int) string {
		for _, l := range pin.looks[p] {
			if l.kind == "breasts" {
				return l.word
			}
		}
		return ""
	}
	count := map[int]map[string]int{}
	for p, g := range groups {
		if s := side(p); g >= 0 && s != "" {
			if count[g] == nil {
				count[g] = map[string]int{}
			}
			count[g][s]++
		}
	}
	for p, g := range groups {
		s := side(p)
		if g < 0 || s == "" {
			continue
		}
		for other, n := range count[g] {
			if other != s && (n > count[g][s] || (n == count[g][s] && other < s)) {
				groups[p] = -1
				break
			}
		}
	}
}
