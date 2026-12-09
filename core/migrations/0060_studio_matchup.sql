-- Head-to-head studio answers from Curate -> Studio matchups.
-- outcome: 'left' or 'right' names the preferred side; 'tie' means about
-- the same. Each answer is kept; the model reads them as a studio prior.
CREATE TABLE studio_matchup (
    matchup_id INTEGER PRIMARY KEY,
    left_studio_id TEXT NOT NULL,
    right_studio_id TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('left', 'right', 'tie')),
    occurred_at_ms INTEGER NOT NULL,
    CHECK (left_studio_id <> right_studio_id)
) STRICT;
CREATE INDEX studio_matchup_left ON studio_matchup(left_studio_id);
CREATE INDEX studio_matchup_right ON studio_matchup(right_studio_id);
