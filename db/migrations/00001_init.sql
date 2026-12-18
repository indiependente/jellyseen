-- +goose Up
-- items records every watched file that jellyseen acted on, or would act on
-- in dry-run mode. Files that are already small are not stored: they are
-- checked again on each run, which is cheap.
CREATE TABLE items (
    jellyfin_id TEXT PRIMARY KEY,
    kind        TEXT    NOT NULL, -- movie | episode
    title       TEXT    NOT NULL,
    arr_id      INTEGER NOT NULL, -- Radarr movie id or Sonarr episode id
    series_id   INTEGER NOT NULL DEFAULT 0,
    old_file_id INTEGER NOT NULL,
    old_size    INTEGER NOT NULL,
    new_size    INTEGER NOT NULL DEFAULT 0,
    command_id  INTEGER NOT NULL DEFAULT 0,
    state       TEXT    NOT NULL, -- candidate | searching | done | no_release
    reason      TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE INDEX items_state ON items (state);

-- flips records the profile a Sonarr series had before jellyseen moved it to
-- the compact profile, so it can be restored once its searches finish.
CREATE TABLE flips (
    series_id          INTEGER PRIMARY KEY,
    original_profile_id INTEGER NOT NULL,
    flipped_at         INTEGER NOT NULL
);

-- +goose Down
DROP TABLE flips;
DROP TABLE items;
