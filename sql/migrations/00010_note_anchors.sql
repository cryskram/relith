-- +goose Up

-- What a note's file looked like when the note was saved. Empty for notes on
-- folders, without a path, or saved before this migration.
ALTER TABLE context_entries ADD COLUMN file_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE context_entries ADD COLUMN commit_hash TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE context_entries DROP COLUMN commit_hash;
ALTER TABLE context_entries DROP COLUMN file_hash;
