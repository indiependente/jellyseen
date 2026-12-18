<p align="center"><img src="assets/static/icon.svg" alt="" width="128"></p>

# jellyseen

Watched it? Shrink it.

jellyseen replaces the movies and episodes you have watched in Jellyfin with
compact releases, through Radarr and Sonarr. New content still arrives in full
quality. After you watch it, the large file is replaced by a small encode from
a quality profile you choose.

It is a single Go binary with a dashboard and an SQLite database.

![The jellyseen dashboard](docs/dashboard.png)

## Features

- **Scan, then replace.** A scan lists the watched files at or above a size
  limit and changes nothing. One click then searches a compact release for
  each file.
- **Schedule.** A job scans and replaces every 6 hours. You can change the
  interval or turn the schedule off.
- **Jellyfin users.** You select the users that count. A file is replaced only
  after each of them watched it.
- **Users for each title.** A movie or a series can have its own users in the
  library.
- **Library.** Movies and TV shows in two tabs, as a grid of posters or a
  list, with a search (Cmd+K or Ctrl+K).
- **Quality profiles.** One compact profile for movies and one for TV shows,
  each selected from the list of Radarr or Sonarr.
- **Skip tag.** A movie or a series with a tag of your choice in Radarr or
  Sonarr is never replaced.
- **Telegram.** The result of a job goes to a chat, a group or a channel.
- **Settings page.** All settings are in the dashboard. jellyseen checks the
  connections before it saves, and a change needs no restart.
- **Stats API.** `GET /api/stats` returns the totals as JSON for dashboard
  widgets.

## Install

Docker:

```sh
docker run -d -v jellyseen:/data -p 8080:8080 ghcr.io/indiependente/jellyseen
```

Binary: download the archive for your system from the
[releases](https://github.com/indiependente/jellyseen/releases) and run
`jellyseen`.

Then open `http://localhost:8080`. The first launch opens the settings page:

1. Enter the URL and the API key of Jellyfin, Sonarr and Radarr, and save.
2. Select the Jellyfin users and the two compact quality profiles, and save.

Two settings come from the environment:

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `:8080` | Listen address of the dashboard |
| `DB_PATH` | `jellyseen.db` (`/data/jellyseen.db` in the image) | SQLite database file |

The dashboard has no authentication, and the database holds the API keys. Run
jellyseen on a trusted network or behind a reverse proxy that adds
authentication.

## How it works

Radarr and Sonarr download the compact release and replace the large file as
a normal quality upgrade. The compact profile must rank the qualities you want
(for example 1080p) above the large ones (remux, 2160p), or the new file is
not an upgrade.

| | Movies (Radarr) | Episodes (Sonarr) |
|---|---|---|
| Profile change | The movie moves to the compact profile for good. | The series moves to the compact profile until the search for the watched episodes finishes, then gets its original profile back. |
| Search | That movie only. | Only the watched episodes. |
| After the replacement | Nothing else to do. | The episode is unmonitored, so Sonarr does not upgrade it again. |

A check every 15 minutes follows the searches. A search ends as **replaced**
when a new file arrives, or as **no release** when it finds nothing or after
the search timeout (24 hours). jellyseen tries a file with no release again
after the retry time (7 days).

jellyseen skips a title that is already on the compact profile.

### Settings

| Setting | Default |
|---|---|
| Replace episodes at or above | 3 GB |
| Replace movies at or above | 10 GB |
| Give up on a search after | 24 hours |
| Search again after no release | 168 hours |
| Skip tag | none |
| Telegram bot token and chat ID | none |

For Telegram, create a bot with [@BotFather](https://t.me/BotFather) and add
the bot to the chat (in a channel, as an administrator that can post). A save
with new values sends a test message. A message goes out when a scan finds
files, when a job starts searches, and when a job fails.

### Homepage widget

```yaml
- jellyseen:
    href: http://jellyseen:8080
    widget:
      type: customapi
      url: http://jellyseen:8080/api/stats
      mappings:
        - { field: saved_bytes, label: Saved, format: bytes }
        - { field: replaced, label: Replaced, format: number }
        - { field: searching, label: Searching, format: number }
```

### Known limits

- While a series is on the compact profile, a new episode of that series that
  airs in that window is also grabbed on the compact profile.
- jellyseen runs as a single instance.
- Your browser loads the posters from TMDB and TheTVDB.

## Development

Requirements: Go 1.27, [sqlc](https://sqlc.dev) and the standalone
[Tailwind CSS CLI](https://tailwindcss.com/blog/standalone-cli) v4. No Node is
necessary.

```sh
make run        # dashboard on http://localhost:8080
make generate   # sqlc, templ and CSS; commit the output
make test       # go test -race ./...
make lint       # golangci-lint v2, with modernize
```

| Path | Contents |
|---|---|
| `cmd/jellyseen` | Entry point |
| `internal/compact` | The replacement logic and the follow-up check |
| `internal/jobs` | Job queue, lock, schedule and worker |
| `internal/jellyfin`, `internal/arr` | API clients |
| `internal/settings` | The settings that the settings page stores |
| `internal/notify` | The Telegram message with the result of a job |
| `internal/store`, `db/` | sqlc queries and goose migrations |
| `internal/web`, `internal/view` | Dashboard handlers and templ views |
| `assets/` | Tailwind input, compiled CSS, `app.js` and htmx, embedded in the binary |
