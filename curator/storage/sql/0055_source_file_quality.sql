-- Video dimensions and bitrate per file, for the minimum-quality setting.
-- NULL means not known yet: rows written before this migration stay NULL
-- until the one-off quality backfill fills them, and an unknown file is never
-- treated as low quality.
ALTER TABLE source_file ADD COLUMN width INTEGER CHECK (width IS NULL OR width >= 0);
ALTER TABLE source_file ADD COLUMN height INTEGER CHECK (height IS NULL OR height >= 0);
ALTER TABLE source_file ADD COLUMN bit_rate INTEGER CHECK (bit_rate IS NULL OR bit_rate >= 0);
