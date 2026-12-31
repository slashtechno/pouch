-- +goose Up

-- What a box was made with, as named by POUCH_VM. So far that was always msb.
ALTER TABLE boxes ADD COLUMN made_with TEXT NOT NULL DEFAULT 'msb';
