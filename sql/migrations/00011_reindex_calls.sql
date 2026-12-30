-- +goose Up

-- Every call site is now recorded, and only keywords are left out. Clearing the
-- change markers makes the next index run re-read every file.
UPDATE documents SET hash = '', mod_time = '1970-01-01 00:00:00';

-- +goose Down

SELECT 1;
