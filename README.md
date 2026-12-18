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

1. **Scan.** Read the movies and episodes that the Jellyfin user
   `JELLYFIN_USER` has marked as played, and list the ones whose file is
   larger than `MOVIE_MIN_GB` or `EPISODE_MIN_GB`. A scan changes nothing.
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
finishes with nothing queued, or after `SEARCH_TIMEOUT`. A download that is
still in the queue is always waited for. Items with no release are tried
again after `RETRY_AFTER`. A job and the check hold the same lock in the
database, so they never change Sonarr or Radarr at the same time.

Items whose movie or series is already on the compact profile are skipped: you
chose that profile, so the file is as small as it gets.

### Known limits

- While a series is on the compact profile (usually minutes, at most
  `SEARCH_TIMEOUT`), a new episode of that series that airs in that window is
  also grabbed on the compact profile.
- Only one Jellyfin user counts as "watched".
- jellyseen runs as a single instance: at startup it marks the jobs left
  running as failed and clears the locks.

## Configuration

All settings come from the environment.

| Variable | Default | Meaning |
|---|---|---|
| `JELLYFIN_URL` | required | Jellyfin base URL |
| `JELLYFIN_API_KEY` | required | Jellyfin API key (Dashboard, API Keys) |
| `JELLYFIN_USER` | `jellyfin` | The user whose watched items count |
| `SONARR_URL`, `SONARR_API_KEY` | required | Sonarr base URL and API key |
| `RADARR_URL`, `RADARR_API_KEY` | required | Radarr base URL and API key |
| `SONARR_PROFILE`, `RADARR_PROFILE` | `Compact 1080p` | Name of the compact quality profile |
| `EPISODE_MIN_GB` | `3` | Episodes at or above this size are replaced |
| `MOVIE_MIN_GB` | `10` | Movies at or above this size are replaced |
| `SEARCH_TIMEOUT` | `24h` | Give up on a search after this long |
| `RETRY_AFTER` | `168h` | Search again for an item that had no release |
| `ADDR` | `:8080` | Listen address of the dashboard |
| `DB_PATH` | `jellyseen.db` | SQLite database file |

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
cp .env.example .env   # fill in the URLs and keys
make run               # dashboard on http://localhost:8080
```

With Docker:

```sh
docker build -t jellyseen .
docker run -d --env-file .env -v jellyseen:/data -p 8080:8080 jellyseen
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
| `internal/store`, `db/` | sqlc queries and goose migrations |
| `internal/web`, `internal/view` | Dashboard handlers and templ views |
| `assets/` | Tailwind input, compiled CSS and htmx, embedded in the binary |
