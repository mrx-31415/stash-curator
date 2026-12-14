-- Scene hooks: a one-line hook per scene for its card, written by a local
-- language model from the scene's title and description. details_hash keys
-- the hook to the text and writer it came from, so an edited description
-- gets a fresh one. hook NULL: written, but the scene has no premise to hook
-- (or no try passed the checks).
CREATE TABLE scene_hook (
    scene_id TEXT PRIMARY KEY REFERENCES source_scene(scene_id) ON DELETE CASCADE,
    details_hash TEXT NOT NULL,
    hook TEXT,
    writer TEXT NOT NULL,
    written_at_ms INTEGER NOT NULL
) STRICT;
