-- What the performer take writer is doing, or did last (one row): stage is
-- 'model' (getting or loading the model), 'bios', 'takes', 'done' or
-- 'memory' (too little was free). performer_ids_json lists the batch in
-- writing order and done counts the finished ones in this stage. A stage
-- other than 'done' or 'memory' only holds while the scene hook job runs.
-- seconds_per_performer is the last measured pace of a whole performer.
CREATE TABLE performer_take_run (
    run_id INTEGER PRIMARY KEY CHECK (run_id = 1),
    stage TEXT NOT NULL CHECK (stage IN ('model', 'bios', 'takes', 'done', 'memory')),
    performer_ids_json TEXT NOT NULL DEFAULT '[]',
    done INTEGER NOT NULL DEFAULT 0 CHECK (done >= 0),
    free_bytes INTEGER,
    seconds_per_performer REAL,
    updated_at_ms INTEGER NOT NULL
) STRICT;
