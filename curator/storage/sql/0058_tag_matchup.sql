-- Head-to-head tag answers from Curate -> Tag matchups (a pilot): two tags
-- that keep appearing together in what you watch, and which one draws you.
-- outcome: 'left' or 'right' names the preferred side; 'tie' means about
-- the same. Each answer is kept; the model does not read them yet.
CREATE TABLE tag_matchup (
    matchup_id INTEGER PRIMARY KEY,
    left_tag_id TEXT NOT NULL,
    right_tag_id TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('left', 'right', 'tie')),
    occurred_at_ms INTEGER NOT NULL,
    CHECK (left_tag_id <> right_tag_id)
) STRICT;
CREATE INDEX tag_matchup_left ON tag_matchup(left_tag_id);
CREATE INDEX tag_matchup_right ON tag_matchup(right_tag_id);
