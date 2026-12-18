-- +goose Up
-- title_users holds the Jellyfin users of a movie or a series that has its
-- own selection. A title with no row uses the default users in the settings.
CREATE TABLE title_users (
    kind        TEXT    NOT NULL, -- movie | series
    provider_id INTEGER NOT NULL, -- TMDB id of a movie, TVDB id of a series
    user_ids    TEXT    NOT NULL, -- JSON array of Jellyfin user ids
    PRIMARY KEY (kind, provider_id)
);

-- +goose Down
DROP TABLE title_users;
