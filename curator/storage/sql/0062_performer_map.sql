-- Performer map: women in the library placed by looks and by the kind of
-- scenes they are in, in groups of alike performers. Rebuilt from the
-- library only when performers' attributes or the scene descriptions
-- change. Watched state is read live from plays, never stored here.
CREATE TABLE performer_map_build (
    build_id INTEGER PRIMARY KEY CHECK (build_id = 1),
    input_fingerprint TEXT NOT NULL,
    built_at_ms INTEGER NOT NULL,
    performer_count INTEGER NOT NULL,
    group_count INTEGER NOT NULL
) STRICT;
CREATE TABLE performer_map_group (
    group_id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    words_json TEXT NOT NULL,
    mix_json TEXT NOT NULL,
    performer_count INTEGER NOT NULL
) STRICT;
-- group_id NULL: open sea (placed on the map, in no group).
CREATE TABLE performer_map_performer (
    performer_id TEXT PRIMARY KEY REFERENCES source_performer(performer_id) ON DELETE CASCADE,
    group_id INTEGER,
    x REAL NOT NULL,
    y REAL NOT NULL
) STRICT;
