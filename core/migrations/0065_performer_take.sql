-- Curator's take on a performer, and a plain bio, written by the local
-- language model from her scenes in the library and the user's matchups.
-- input_hash covers only facts that change meaningfully (plays and matchup
-- records in buckets), so a take is rewritten after real changes. take or
-- bio NULL: written, but no try passed the checks. suggest_scene_id is the
-- never-played scene the take ends on; once it is played, the sentence
-- suggest_sentence is hidden instead of rewriting. requested_at_ms: the user
-- asked for a (re)write (Rewrite, or first open of her page).
CREATE TABLE performer_take (
    performer_id TEXT PRIMARY KEY REFERENCES source_performer(performer_id) ON DELETE CASCADE,
    input_hash TEXT NOT NULL,
    take TEXT,
    bio TEXT,
    suggest_scene_id TEXT,
    suggest_sentence TEXT,
    facts TEXT NOT NULL,
    writer TEXT NOT NULL,
    written_at_ms INTEGER NOT NULL,
    requested_at_ms INTEGER
) STRICT;

-- Bios Curator wrote into Stash's performer bio field, exactly as written,
-- so it can recognise its own and leave edited ones alone.
CREATE TABLE performer_bio_write (
    performer_id TEXT PRIMARY KEY REFERENCES source_performer(performer_id) ON DELETE CASCADE,
    bio TEXT NOT NULL,
    written_at_ms INTEGER NOT NULL
) STRICT;

-- When the hook writer last looked for performers needing a take. The look
-- reads the ladder and every target's facts, so it runs at most every half
-- hour (or at once when a take is asked for), not on every operation.
CREATE TABLE performer_take_check (
    check_id INTEGER PRIMARY KEY CHECK (check_id = 1),
    checked_at_ms INTEGER NOT NULL
) STRICT;
