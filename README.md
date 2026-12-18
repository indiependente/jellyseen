<p align="center"><img src="assets/static/icon.svg" alt="" width="128"></p>

# jellyseen

Watched it? Shrink it.

jellyseen replaces the movies and episodes you have watched in Jellyfin with
compact releases, through Radarr and Sonarr. New content still arrives in full
quality; after you watch it, the large file is replaced by a small encode (for
example a 1080p x265 or AV1 release) from a quality profile you choose.

It is a single Go binary with a small dashboard (htmx, templ, Tailwind CSS with
daisyUI) and an SQLite database.

![The jellyseen dashboard after its first job: 119.5 GB saved, 27 files replaced and 14 still searching](docs/dashboard.png)

## How it works

jellyseen works in two steps, each a **job**:

1. **Scan.** Read the movies and episodes that the selected Jellyfin users
   have marked as played, and list the ones whose file is at or above the
   size limit for movies or for episodes. A scan changes nothing.
2. **Search and replace.** From the scan's page, one click queues a job that
   searches a compact release for each file the scan found. Each file is
   checked again first, so a file that is no longer watched or large is
   skipped. A scan can be applied once.

Jobs wait in a queue in the database and run one at a time, in the order they
were queued. Each job has a page that lists the files it found and what
happened to them since.

A schedule also queues a job every 6 hours that scans and replaces in one go.
Change the interval on the dashboard, or set it to 0 to turn the schedule off.
The first scheduled job comes one interval after jellyseen starts, so you have
time to scan and review first.

Radarr and Sonarr then download the compact release and replace the large file
as a normal quality upgrade. The compact profile must rank the qualities you
want (for example 1080p) above the large ones (remux, 2160p), or the new file
is not an upgrade.

| | Movies (Radarr) | Episodes (Sonarr) |
|---|---|---|
| Profile change | The movie moves to the compact profile for good. | Sonarr has one profile per series, so the series moves to the compact profile only until the search for the watched episodes finishes, then gets its original profile back. |
| Search | That movie only. | Only the watched episodes. |
| After the replacement | Nothing else to do. | The episode is unmonitored, so Sonarr does not upgrade it back to the original profile. |

A check every 15 minutes follows the searches in progress. A search ends as
**replaced** when a new file arrives, or as **no release** when the search
finishes with nothing queued, or after the search timeout. A download that is
still in the queue is always waited for. Items with no release are tried
again after the retry time. A job and the check hold the same lock in the
database, so they never change Sonarr or Radarr at the same time.

Items whose movie or series is already on the compact profile are skipped: you
chose that profile, so the file is as small as it gets.

### Who must watch a file

You select one or more Jellyfin users on the settings page. These are the
default users. A file counts as watched only when each of them watched it, so
nobody gets the compact file before they see the full one.

A movie or a series can have its own users: open **Library** and select the
users of that title. A title with no user selected uses the default users.
For example, a series that only one person follows can be replaced when that
person watched it.

The library shows the movies and the TV shows in two tabs, as a grid of
posters or as a list. Press Cmd+K (or Ctrl+K) to search the two kinds at the
same time. Your browser loads each poster from TMDB or TheTVDB, with the URL
that Radarr or Sonarr gives.

### Titles that are never replaced

Set a **skip tag** on the settings page, for example `keep`, and add the tag
with that name to a movie in Radarr or to a series in Sonarr. jellyseen never
replaces a title that has the tag, and the library shows it as "Skipped".
A search that started before you added the tag still finishes.

### Telegram messages

jellyseen can send the result of each job to a Telegram chat, a group or a
channel. Create a bot with [@BotFather](https://t.me/BotFather), add the bot
to the chat (in a channel, as an administrator that can post), and enter the
bot token and the chat ID on the settings page. A save with new values sends
a test message, and the values are not saved if Telegram refuses it.

A message goes out when a scan finds files, when a job starts searches, and
when a job fails. A job that finds nothing sends nothing.

### Known limits

- While a series is on the compact profile (usually minutes, at most
  the search timeout), a new episode of that series that airs in that window is
  also grabbed on the compact profile.
- jellyseen runs as a single instance: at startup it marks the jobs left
  running as failed and clears the locks.

## Configuration

Open the dashboard and select **Settings**. On the first launch the dashboard
opens the settings page for you: save the connections first, then select the
Jellyfin users and the two compact quality profiles from the lists that the
page shows. Movies and TV shows each have their own profile, and jellyseen
stores the ID of each, so a profile that you rename stays selected. jellyseen checks each
connection before it saves, and the next job uses the saved settings: no
restart is necessary.

| Setting | Default | Meaning |
|---|---|---|
| Jellyfin URL and API key | none | Jellyfin base URL, and a key from Dashboard, API Keys |
| Jellyfin users | none | The default users: a file counts as watched when each of them watched it |
| Sonarr URL and API key | none | Sonarr base URL and API key |
| Radarr URL and API key | none | Radarr base URL and API key |
| Compact quality profile for TV shows | none | A quality profile of Sonarr, from the list that the page shows |
| Compact quality profile for movies | none | A quality profile of Radarr, from the list that the page shows |
| Replace episodes at or above | 3 GB | Episodes at or above this size are replaced |
| Replace movies at or above | 10 GB | Movies at or above this size are replaced |
| Give up on a search after | 24 hours | The search timeout |
| Search again after no release | 168 hours | The retry time for an item that had no release |
| Skip tag | none | A Radarr and Sonarr tag: a movie or a series with this tag is never replaced |
| Telegram bot token and chat ID | none | Where jellyseen sends the result of each job. Both empty: no message |

The settings are stored in the database, API keys included. The page does not
show a stored key: leave a key field empty to keep the stored key. A job that
starts before the settings are complete fails with a message.

Two settings come from the environment, because jellyseen needs them before it
can open the database:

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `:8080` | Listen address of the dashboard |
| `DB_PATH` | `jellyseen.db` | SQLite database file |

If you upgrade from v0.2, enter the values of your old environment variables
on the settings page once. jellyseen no longer reads them.

`GET /api/stats` returns the totals as JSON (`saved_bytes`, `replaced`,
`searching`, `no_release`, `queued_jobs`), for example for Homepage's
`customapi` widget:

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

The dashboard has no authentication: run it on a trusted network or behind a
reverse proxy that adds it.

## Run

```sh
make run   # dashboard on http://localhost:8080, then open Settings
```

With Docker:

```sh
docker build -t jellyseen .
docker run -d -v jellyseen:/data -p 8080:8080 jellyseen
```

## Development

Requirements: Go 1.27, [sqlc](https://sqlc.dev), and the standalone
[Tailwind CSS CLI](https://tailwindcss.com/blog/standalone-cli) v4. templ is a
Go tool dependency, and daisyUI is vendored in `assets/css/daisyui.mjs`, so no
Node is needed.

```sh
make generate   # sqlc, templ and CSS; commit the output
make test       # go test -race ./...
make lint       # golangci-lint v2, with modernize
```

Layout:

| Path | Contents |
|---|---|
| `cmd/jellyseen` | Entry point |
| `internal/compact` | The replacement logic (one pass, and the follow-up check) |
| `internal/jobs` | Job queue, lock, schedule and worker |
| `internal/jellyfin`, `internal/arr` | API clients |
| `internal/settings` | The settings that the settings page stores |
| `internal/notify` | The Telegram message with the result of a job |
| `internal/store`, `db/` | sqlc queries and goose migrations |
| `internal/web`, `internal/view` | Dashboard handlers and templ views |
| `assets/` | Tailwind input, compiled CSS, `app.js` and htmx, embedded in the binary |
