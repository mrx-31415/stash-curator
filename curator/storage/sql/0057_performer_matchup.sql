-- Head-to-head performer answers from Curate -> Performer matchups.
-- outcome: 'left' or 'right' names the preferred side; 'tie' means about
-- the same. Each answer is kept; the model reads them as a performer prior.
CREATE TABLE performer_matchup (
    matchup_id INTEGER PRIMARY KEY,
    left_performer_id TEXT NOT NULL,
    right_performer_id TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('left', 'right', 'tie')),
    occurred_at_ms INTEGER NOT NULL,
    CHECK (left_performer_id <> right_performer_id)
) STRICT;
CREATE INDEX performer_matchup_left ON performer_matchup(left_performer_id);
CREATE INDEX performer_matchup_right ON performer_matchup(right_performer_id);
