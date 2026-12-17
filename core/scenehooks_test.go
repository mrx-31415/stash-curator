package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSceneHookCleanKeepsOnlyNamelessSuggestiveLines(t *testing.T) {
	src := sceneHookSource{
		title:   "Late Review",
		details: "Mia is a manager who keeps Tom, her new assistant, after hours. The office empties out and she locks the door.",
		names:   []string{"Mia Rae"},
	}
	for _, tc := range []struct{ in, want string }{
		{"The manager whose reviews always run past closing.\nMore text", "The manager whose reviews always run past closing."},
		{`"He stays late; she has other plans for the report."`, "He stays late; she has other plans for the report."},
		{"Mia keeps the office open a little longer.", ""},             // a performer
		{"Keeps Tom back after hours for a very thorough review.", ""}, // a name only the description capitalises
		{"The review ends with a messy surprise.", ""},                 // explicit
		{"none", ""},
		{"I cannot create explicit content, but I'd be happy to help with other ideas.", ""},
		{"Kisses 18-year-old models, then picks a favourite.", ""},
		{"The only one at the party with a blow job in mind.", ""},                                 // explicit, two words
		{"A young boy's crush on the neighbour gets out of hand.", ""},                             // never a minor
		{"It seems the title and description are identical.", ""},                                  // about the text
		{"The girl who gets her revenge, but not in the way you'd expect.", ""},                    // no "you"
		{"He waits too long to say what he wants.", ""},                                            // about him alone
		{"His mom's divorce party gets out of hand.", "His mom's divorce party gets out of hand."}, // her, as a noun
		{"Blonde doctor teaches a sexist patient a lesson that costs him.", "Blonde doctor teaches a sexist patient a lesson that costs him."},
		{"A manager, an assistant, an empty office, a locked door, a report nobody will ever read again.", ""}, // too long
	} {
		if got := sceneHookClean(tc.in, src); got != tc.want {
			t.Errorf("sceneHookClean(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A writer that breaks the rules gets asked again; one that says there is no
// premise is not.
func TestSceneHookRetriesUntilAHookPasses(t *testing.T) {
	answers := []string{"Mia stays late again.", "The manager whose reviews always run past closing."}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := "none"
		if calls < len(answers) {
			answer = answers[calls]
		}
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
	}))
	defer server.Close()
	writer := &llamaServer{base: server.URL}
	src := sceneHookSource{id: "1", title: "Late Review", details: "Mia keeps her assistant after hours to go over a report.", names: []string{"Mia Rae"}}
	hook, err := writer.hook(src, &sceneHookPhraseCounts{})
	if err != nil || hook != "The manager whose reviews always run past closing." || calls != 2 {
		t.Fatalf("hook = %q, %v after %d calls", hook, err, calls)
	}
	hook, err = writer.hook(src, &sceneHookPhraseCounts{}) // the server now says none
	if err != nil || hook != "" || calls != 3 {
		t.Fatalf("no-premise hook = %q, %v after %d calls", hook, err, calls)
	}
}

// A stored hook is only served while the title and description it was
// written from are unchanged.
func TestSceneHookGoesStaleWhenTheDescriptionChanges(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO source_scene(scene_id, studio_id, source_hash, title, details) VALUES
('1', NULL, 'h', 'Late Review', 'She keeps her assistant after hours.'),
('2', NULL, 'h', 'Short', 'x')`); err != nil {
		t.Fatal(err)
	}
	sources := []sceneHookSource{
		{id: "1", hash: sceneHookHash("Late Review", "She keeps her assistant after hours.")},
		{id: "2", hash: sceneHookHash("Short", "x")},
	}
	if err := storeSceneHooks(db, sources, []string{"The manager whose reviews run past closing.", ""}); err != nil {
		t.Fatal(err)
	}
	hooks, err := currentSceneHooks(db, []string{"1", "2", "3"})
	if err != nil || len(hooks) != 1 || hooks["1"] != "The manager whose reviews run past closing." {
		t.Fatalf("hooks = %v, %v", hooks, err)
	}
	if _, err := db.Exec(`UPDATE source_scene SET details = 'A new description.' WHERE scene_id = '1'`); err != nil {
		t.Fatal(err)
	}
	if hooks, err := currentSceneHooks(db, []string{"1"}); err != nil || len(hooks) != 0 {
		t.Fatalf("stale hooks = %v, %v", hooks, err)
	}
}

// A phrase other hooks already lean on sends the writer back for another
// try; when every try repeats, the least repetitive one is kept.
func TestSceneHookAvoidsPhrasesOtherHooksOveruse(t *testing.T) {
	answers := []string{"A garage visit turns into a very personal favour.", "Fixes the garage door, then stays for the tan lines."}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answers[min(calls, len(answers)-1)]}}}})
		calls++
	}))
	defer server.Close()
	used := &sceneHookPhraseCounts{}
	used.add("Office drinks turn into a very personal review.")
	used.add("Yoga class turns into a very personal lesson.")
	writer := &llamaServer{base: server.URL}
	src := sceneHookSource{id: "1", title: "Stuck", details: "Her garage door is stuck, so she calls a handyman on a hot afternoon."}
	hook, err := writer.hook(src, used)
	if err != nil || hook != answers[1] || calls != 2 {
		t.Fatalf("hook = %q, %v after %d calls", hook, err, calls)
	}
	// Every try repeats: the least repetitive one is still better than none.
	answers = []string{"Garage trouble turns into a very personal favour."}
	calls = 0
	if hook, _ := writer.hook(src, used); hook != answers[0] || calls != sceneHookTries {
		t.Fatalf("fallback hook = %q after %d calls", hook, calls)
	}
}

func TestCPUUnsupported(t *testing.T) {
	const celeron = "processor\t: 0\nmodel name\t: Intel(R) Celeron(R) J4125 CPU @ 2.00GHz\n" +
		"flags\t\t: fpu sse sse2 ssse3 sse4_1 sse4_2 movbe popcnt aes rdrand sha_ni\nbugs\t\t: spectre_v1\n"
	const haswell = "processor\t: 0\nflags\t\t: fpu sse4_2 fma avx f16c rdrand bmi1 avx2 bmi2\n"
	if reason := cpuUnsupported(celeron); !strings.Contains(reason, "AVX support") {
		t.Errorf("Celeron J4125: %q", reason)
	}
	if reason := cpuUnsupported(strings.Replace(haswell, " avx2", "", 1)); !strings.Contains(reason, "AVX2 support") {
		t.Errorf("AVX only: %q", reason)
	}
	for name, info := range map[string]string{"Haswell": haswell, "no flags line": "processor\t: 0\n", "empty": ""} {
		if reason := cpuUnsupported(info); reason != "" {
			t.Errorf("%s: %q", name, reason)
		}
	}
}
