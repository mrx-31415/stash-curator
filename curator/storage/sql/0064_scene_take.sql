-- Curator's takes: one or two sentences per top pick on why the scene is
-- good, written by the local language model from its description, with the
-- user's taste choosing the focus (never stated). input_hash keys the take to
-- the text, cast, focus and writer it came from. take NULL: written, but no
-- try passed the checks.
CREATE TABLE scene_take (
    scene_id TEXT PRIMARY KEY REFERENCES source_scene(scene_id) ON DELETE CASCADE,
    input_hash TEXT NOT NULL,
    take TEXT,
    writer TEXT NOT NULL,
    written_at_ms INTEGER NOT NULL
) STRICT;

-- How far down each lane the user has scrolled under the current model, so
-- the hook writer can stay a screen ahead of them.
CREATE TABLE scene_hook_horizon (
    model_id TEXT NOT NULL,
    lane TEXT NOT NULL,
    position INTEGER NOT NULL CHECK (position >= 0),
    seen_at_ms INTEGER NOT NULL,
    PRIMARY KEY (model_id, lane)
) STRICT, WITHOUT ROWID;
