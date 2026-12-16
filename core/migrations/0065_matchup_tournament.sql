-- Finished matchup tournaments (Curate -> Performer or Studio matchups ->
-- Tournament), so a ladder can show who won them. kind: 'performer' or
-- 'studio'; the ids are performer or studio ids. runner_up_id NULL when the
-- final was a walkover.
CREATE TABLE matchup_tournament (
    tournament_id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('performer', 'studio')),
    champion_id TEXT NOT NULL,
    runner_up_id TEXT,
    size INTEGER NOT NULL CHECK (size >= 2),
    finished_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX matchup_tournament_champion ON matchup_tournament(kind, champion_id);
