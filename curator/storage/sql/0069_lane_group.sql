-- Stash groups that mirror a lane (Settings -> Stash groups), so apps that
-- only talk to Stash can play Curator's picks. One row per group Curator
-- created. name is what Curator called it: a group whose name in Stash is
-- anything else is no longer Curator's to change or delete.
CREATE TABLE lane_group (
    lane TEXT NOT NULL,
    mood_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    name TEXT NOT NULL,
    PRIMARY KEY (lane, mood_id)
) STRICT;
