-- +goose Up

ALTER TABLE chunks ADD COLUMN start_line INTEGER NOT NULL DEFAULT 1;

-- Symbol lines, chunk boundaries and import edges are now computed differently.
-- Clearing the change markers makes the next index run re-read every file.
UPDATE documents SET hash = '', mod_time = '1970-01-01 00:00:00';

-- +goose Down

ALTER TABLE chunks DROP COLUMN start_line;
