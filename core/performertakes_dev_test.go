package main

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestPerformerFactsOnBiographies picks facts from the biographies in
// CURATOR_BIOGRAPHIES (a JSON list of {"name", "bio"}) with a running
// llama.cpp server at CURATOR_LLAMA_URL, and prints them. Development aid.
func TestPerformerFactsOnBiographies(t *testing.T) {
	path, server := os.Getenv("CURATOR_BIOGRAPHIES"), os.Getenv("CURATOR_LLAMA_URL")
	if path == "" || server == "" {
		t.Skip("CURATOR_BIOGRAPHIES or CURATOR_LLAMA_URL not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var people []struct{ Name, Bio string }
	if err := json.Unmarshal(raw, &people); err != nil {
		t.Fatal(err)
	}
	with := 0
	for _, person := range people {
		started := time.Now()
		writer := &llamaServer{base: server, timeout: 10 * time.Minute}
		facts, err := writer.performerFacts(performerTakeSource{name: person.Name, tpdbBio: person.Bio})
		if err != nil {
			t.Fatal(err)
		}
		if len(facts) > 0 {
			with++
		}
		fmt.Printf("### %s (%.0fs)\n", person.Name, time.Since(started).Seconds())
		for _, fact := range facts {
			fmt.Printf("  + %s\n      < %s\n", fact.text, fact.quote)
		}
	}
	fmt.Printf("%d of %d have facts\n", with, len(people))
}
