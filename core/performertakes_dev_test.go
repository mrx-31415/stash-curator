package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestPerformerTakesOnDatabase writes performer takes on a sidecar copy
// with a local llama.cpp server and model, for the performers listed in
// CURATOR_PERFORMER_IDS, and prints them. Development aid: it changes the
// copy at CURATOR_PERFORMER_DB (migrates it, turns the setting on).
func TestPerformerTakesOnDatabase(t *testing.T) {
	path, server, model := os.Getenv("CURATOR_PERFORMER_DB"), os.Getenv("CURATOR_LLAMA_SERVER"), os.Getenv("CURATOR_PERFORMER_MODEL")
	ids := strings.Split(os.Getenv("CURATOR_PERFORMER_IDS"), ",")
	if path == "" || server == "" || model == "" || ids[0] == "" {
		t.Skip("CURATOR_PERFORMER_DB, CURATOR_LLAMA_SERVER, CURATOR_PERFORMER_MODEL or CURATOR_PERFORMER_IDS not set")
	}
	db, err := openDatabase(path, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db, nowMs()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json = json_set(config_json, '$.scene_hooks', json('true'), '$.performer_takes', json('true')) WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := db.Exec(`INSERT INTO performer_take (performer_id, input_hash, facts, writer, written_at_ms, requested_at_ms)
VALUES (?, '', '', '', 0, 1) ON CONFLICT(performer_id) DO UPDATE SET requested_at_ms = 1`, id); err != nil {
			t.Fatal(err)
		}
	}
	todo, lib, err := performerTakeTodo(db)
	if err != nil {
		t.Fatal(err)
	}
	var asked []performerTakeSource
	for _, src := range todo {
		if src.requested {
			asked = append(asked, src)
		}
	}
	writer, err := startLlamaServer(server, model, 8, performerTakeContext)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.stop()
	written, none, err := writePerformerTakes(db, writer, asked, lib, func(k, n int) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("written %d, none %d", written, none)
	for _, src := range asked {
		var take, bio, suggest *string
		if err := db.QueryRow(`SELECT take, bio, suggest_sentence FROM performer_take WHERE performer_id = ?`, src.id).Scan(&take, &bio, &suggest); err != nil {
			t.Fatal(err)
		}
		show := func(p *string) string {
			if p == nil {
				return "(none)"
			}
			return *p
		}
		fmt.Printf("=== %s\nTAKE: %s\nSUGGEST: %s\nBIO: %s\n\n", src.name, show(take), show(suggest), show(bio))
	}
}
