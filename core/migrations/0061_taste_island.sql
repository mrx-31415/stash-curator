-- Taste map islands: groups of alike scenes and a 2-D layout, rebuilt from
-- the library (tags, studios, descriptions) only when those change. Watched
-- state is read live from plays, never stored here.
CREATE TABLE taste_island_build (
    build_id INTEGER PRIMARY KEY CHECK (build_id = 1),
    input_fingerprint TEXT NOT NULL,
    built_at_ms INTEGER NOT NULL,
    scene_count INTEGER NOT NULL,
    island_count INTEGER NOT NULL
) STRICT;
CREATE TABLE taste_island (
    island_id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    tags_json TEXT NOT NULL,
    scene_count INTEGER NOT NULL
) STRICT;
-- island_id NULL: open sea (placed on the map, on no island).
CREATE TABLE taste_island_scene (
    scene_id TEXT PRIMARY KEY REFERENCES source_scene(scene_id) ON DELETE CASCADE,
    island_id INTEGER,
    x REAL NOT NULL,
    y REAL NOT NULL
) STRICT;
