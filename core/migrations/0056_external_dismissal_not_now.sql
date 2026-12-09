-- Find no longer offers Not now: a dismissed StashDB scene stays hidden. Turn
-- every Not now row into Not interested, expired ones included, so scenes
-- whose 30 days ran out leave Find again. The kind CHECK still allows
-- 'not_now' (changing it means rebuilding the table); the backend no longer
-- writes it.
UPDATE external_dismissal SET kind = 'not_interested', expires_at_ms = NULL WHERE kind = 'not_now';
