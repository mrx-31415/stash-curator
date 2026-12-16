-- "Did you know" facts about a performer, picked by the local language model
-- from her ThePornDB biography. quote is the part of the biography a fact was
-- taken from, shown as its source with source_url. hidden_at_ms: the user
-- found it not interesting; the row stays, so that picking again from the
-- same text doesn't bring it back.
CREATE TABLE performer_fact (
    fact_id INTEGER PRIMARY KEY,
    performer_id TEXT NOT NULL REFERENCES source_performer(performer_id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    fact TEXT NOT NULL,
    quote TEXT NOT NULL,
    source_url TEXT NOT NULL,
    written_at_ms INTEGER NOT NULL,
    hidden_at_ms INTEGER,
    UNIQUE (performer_id, quote)
) STRICT;
