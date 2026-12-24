// "Your taste" for Alcova: the same summary Insights shows in Stash, as blocks
// that Alcova draws (its docs/v1/plugin-pages.md). Things are given by id, as
// their names are Alcova's to show or hide.
package main

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

type alcovaMap = map[string]any

// alcovaNumber is a number, and false for null.
func alcovaNumber(v jVal) (float64, bool) {
	n, err := strconv.ParseFloat(v.marshalCompact(), 64)
	return n, err == nil
}

func alcovaInsights(db dbx) (alcovaMap, error) {
	taste, err := tasteSummary(db)
	if err != nil {
		return nil, err
	}
	totals := taste.get("totals")
	number := func(v jVal, key string) float64 { n, _ := alcovaNumber(v.get(key)); return n }
	page := func(about string, sections []alcovaMap) alcovaMap {
		return alcovaMap{"id": "insights", "name": "Insights", "about": about, "sections": sections}
	}
	section := func(title, about string, blocks ...alcovaMap) alcovaMap {
		return alcovaMap{"title": title, "about": about, "blocks": blocks}
	}
	text := func(words string) alcovaMap { return alcovaMap{"block": "text", "text": words} }
	thing := func(kind string, v jVal, key string) alcovaMap {
		id, _ := strconv.ParseInt(v.get(key).asString(), 10, 64)
		return alcovaMap{"kind": kind, "id": id}
	}
	tag := func(v jVal) alcovaMap { return thing("tag", v, "tag_id") }

	watched := number(totals, "scenes_played")
	if watched == 0 {
		return page("", []alcovaMap{section("", "", text("Watch a few scenes first. What you like then shows here."))}), nil
	}
	count := func(label, key string) alcovaMap {
		return alcovaMap{"label": label, "value": number(totals, key), "unit": "count"}
	}
	date := func(label, key string) alcovaMap {
		return alcovaMap{"label": label, "value": math.Max(0, math.Floor(number(totals, key)/1000)), "unit": "date"}
	}
	sections := []alcovaMap{section("", "", alcovaMap{"block": "numbers", "numbers": []alcovaMap{
		count("Plays", "plays"), count("Scenes watched", "scenes_played"), count("Tags you rated", "answered_tags"),
		date("First play", "first_played_at_ms"), date("Last play", "as_of_ms"),
	}})}

	points := []string{}
	for _, w := range taste.get("windows").arr {
		points = append(points, "Until "+time.UnixMilli(int64(number(w, "end_ms"))).UTC().Format("2 Jan 2006"))
	}
	lines := []alcovaMap{}
	for _, like := range taste.get("likes").arr {
		values := []any{}
		for _, v := range like.get("trend").arr {
			if share, ok := alcovaNumber(v); ok {
				values = append(values, share)
			} else {
				values = append(values, nil)
			}
		}
		row := alcovaMap{"thing": tag(like), "values": values, "value": math.Min(1, number(like, "watched_scenes")/watched)}
		if answer, ok := alcovaNumber(like.get("answer")); ok && answer > 0 {
			row["note"] = "you rated it high"
		}
		lines = append(lines, row)
	}
	most := text("No tag is a sure like yet. Rating tags helps.")
	if len(lines) > 0 && len(points) > 0 {
		most = alcovaMap{"block": "lines", "unit": "share", "points": points, "rows": lines}
	}
	sections = append(sections, section("What you watch most", "Tags you surely like, by how many of the scenes you watched have them. The lines go by three months at a time.", most))

	apart := []alcovaMap{}
	for _, list := range [][2]string{{"more", "You watch far more of"}, {"passed", "Your library is full of, you pass over"}} {
		rows := []alcovaMap{}
		for _, item := range taste.get("apart").get(list[0]).arr {
			rows = append(rows, alcovaMap{"thing": tag(item), "values": []float64{number(item, "watched_share"), number(item, "library_share")},
				"note": fmt.Sprintf("%.1f×", math.Exp(number(item, "lift")))})
		}
		if len(rows) > 0 {
			apart = append(apart, section(list[1], "", alcovaMap{"block": "bars", "unit": "share", "series": []string{"What you watch", "Your library"}, "rows": rows}))
		}
	}
	sections = append(sections, apart...)

	moved := []alcovaMap{}
	for _, way := range []string{"rising", "fading"} {
		for _, item := range taste.get("shift").get(way).arr {
			moved = append(moved, alcovaMap{"thing": tag(item), "from": number(item, "before"), "to": number(item, "recent")})
		}
	}
	if len(moved) > 0 {
		sections = append(sections, section("Lately", "The last 90 days against everything before, as a share of what you watched.", alcovaMap{"block": "changes", "unit": "share", "rows": moved}))
	}

	then := []alcovaMap{}
	dormant := []alcovaMap{}
	for _, item := range taste.get("dormant").arr {
		dormant = append(dormant, alcovaMap{"thing": thing(item.get("entity_type").asString(), item, "entity_id"),
			"note": "last " + time.UnixMilli(int64(number(item, "last_played_at_ms"))).UTC().Format("Jan 2006")})
	}
	if len(dormant) > 0 {
		then = append(then, alcovaMap{"block": "things", "title": "Used to watch a lot", "things": dormant})
	}
	never := []alcovaMap{}
	for _, item := range taste.get("dislikes").arr {
		never = append(never, alcovaMap{"thing": tag(item)})
	}
	if len(never) > 0 {
		then = append(then, alcovaMap{"block": "things", "title": "Not for you", "tone": "bad", "things": never})
	}
	if len(then) > 0 {
		sections = append(sections, section("Then and never", "", then...))
	}

	again := []alcovaMap{}
	for _, item := range taste.get("rediscovered").arr {
		id, _ := strconv.ParseInt(item.get("scene_id").asString(), 10, 64)
		months := max(6, int(math.Round(number(item, "longest_gap_ms")/(30.44*86_400_000))))
		note := fmt.Sprintf("Came back after %d months", months)
		if returns := int(number(item, "returns")); returns > 1 {
			note = fmt.Sprintf("Came back %d times, once after %d months", returns, months)
		}
		again = append(again, alcovaMap{"id": id, "note": note})
	}
	if len(again) > 0 {
		sections = append(sections, section("Rediscovered", "Scenes you came back to after half a year or more.", alcovaMap{"block": "scenes", "scenes": again}))
	}
	return page("What Curator knows about your taste.", sections), nil
}
