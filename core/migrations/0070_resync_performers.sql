-- Performer syncs used to keep the old value when a rating or another detail
-- was cleared in Stash, yet stored the new source hash, so later syncs skipped
-- the row as unchanged. Forget the hashes and the performer watermark: the next
-- sync reads every performer again and stores what Stash holds now.
UPDATE source_performer SET source_hash = '';
UPDATE sync_cursor
SET watermark = NULL, baseline_watermark = NULL,
    page_cursor = CASE WHEN page_cursor IS NULL THEN NULL ELSE '1' END
WHERE entity_type = 'performer';
