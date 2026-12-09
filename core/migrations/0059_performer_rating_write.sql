-- Performer ratings Curator wrote to Stash from your matchup ladder (Curate ->
-- Your ladder -> Write to Stash ratings). original_rating100 is the rating
-- before Curator first wrote one (NULL: unrated), so it can be restored;
-- written_rating100 is what Curator wrote. While Stash still holds the
-- written value, the model reads original_rating100 instead: a rating
-- Curator derived from your answers is not new evidence about you.
CREATE TABLE performer_rating_write (
    performer_id TEXT PRIMARY KEY,
    original_rating100 INTEGER,
    written_rating100 INTEGER NOT NULL CHECK (written_rating100 BETWEEN 1 AND 100),
    written_at_ms INTEGER NOT NULL
) STRICT;
