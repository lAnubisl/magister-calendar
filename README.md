# Magister Calendar

One-way synchronization from Magister to a dedicated Google Calendar, implemented in Go and intended to run once per cron invocation. Each run refreshes credentials when necessary, reads the entire configured timetable window, reconciles Google events, records its result, and exits.

The Google calendar is entirely managed by this app. Within the synchronized window, Magister is authoritative: changed lessons are updated, new lessons are created, and cancelled, removed, duplicate, or stray events are removed. Historical events outside that window are retained.

## Project layout

```text
cmd/magister-calendar/   Application entry point
internal/app/           Configuration, authentication, API clients, reconciliation
scripts/                CD build and atomic executable deployment
.woodpecker.yaml        Two-step build and deploy pipeline
DEPLOYMENT.md           Current CD setup, access requirements, and recovery
config.example.json     All runtime settings, with local-development defaults
```

Runtime requirements are a Linux or Windows machine with outbound HTTPS access, a writable persistent state directory, a valid Magister token file, and a Google service-account key. The normal scheduled job has no Python dependency and runs no browser.

## Build

Requires Go 1.26 or newer; Go 1.27 is used by CI.

```sh
go mod download
go build -trimpath -buildvcs=false -o bin/magister-calendar ./cmd/magister-calendar
```

Build a Windows executable with Go installed on PATH:

```powershell
go build -trimpath -o magister-calendar.exe ./cmd/magister-calendar
```

Linux cross-compilation:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/linux-amd64/magister-calendar ./cmd/magister-calendar
```

To build the deployment artifact and generate its checksum from a POSIX shell, run:

```sh
sh scripts/build.sh
```

This targets Linux ARMv6 and writes the executable and SHA-256 manifest to `dist/`.

## Credentials and initial setup

1. Copy `config.example.json` to `config.json` and set the school URL, timetable owner's person ID, and Google Calendar ID. The timetable owner can differ from a parent account's own ID.
2. Put the Magister token JSON at the path specified by `magister_token_file`. The file must contain `access_token`, `refresh_token`, `client_id`, and `scope`, plus expiry information. Obtain the initial tokens through a trusted external authentication flow; this repository does not include an interactive login or MFA tool.
3. Enable the Google Calendar API in your Google Cloud project, create a service account, and download its JSON key. Place it at `google_service_account_file`.
4. Create a dedicated Google calendar and share it with the key file's `client_email` using **Make changes to events**. Set `google_calendar_id` to that calendar's ID.

Create configuration and credential files locally for each installation. They must be copied separately during deployment and excluded from build artifacts.

All runtime parameters are in the JSON configuration file. Private keys and rotating tokens remain in separate credential/state files referenced by that file: the app must be able to persist replacement tokens between scheduled executions. No username, password, OTP, service-account private key, or token is printed by the Go app.

The Google service account signs short-lived RS256 assertions for Google's token endpoint. It obtains new access tokens automatically without browser consent or a Google refresh token. Magister uses its separate rotating refresh token. Google access is limited to calendars shared with that service account and the `calendar.events` scope. [Google authentication reference](https://developers.google.com/identity/protocols/oauth2/service-account).

## Configuration

```sh
./bin/magister-calendar
```

Configuration uses the `Config` type in `internal/app/config.go` and Go's standard-library `encoding/json` package. On startup the app reads `config.json` from its working directory, performs one sync, and exits. It has no commands or command-line options. Start it from the directory containing `config.json`. All settings come from this file; process environment variables do not override them. Unknown fields, incorrect types, invalid values, and trailing JSON documents are rejected. Relative paths resolve against the configuration file's directory, so cron's working directory does not affect behavior.

Use JSON numbers for IDs and counts, booleans for switches, and strings for paths, dates, and durations (such as `"30s"` or `"10m"`). Omitted optional settings use the defaults below. JSON does not support comments. See `config.example.json` for a complete example.

| JSON field | Default | Purpose |
| --- | --- | --- |
| `school_url` | required | School URL, e.g. `https://your-school.magister.net` |
| `person_id` | required | Positive ID of the timetable owner |
| `magister_token_file` | `private/mobile-tokens.json` | Writable, persistent Magister tokens |
| `chunk_days` | `7` | Source request chunk size, 1–31 days |
| `google_service_account_file` | `private/google-service-account.json` | Readable service-account key JSON |
| `google_token_cache_file` | `private/google-service-tokens.json` | Writable Google access-token cache |
| `google_calendar_id` | required | Dedicated target calendar ID |
| `state_dir` | `private` | Writable directory for run reports |
| `timezone` | `Europe/Amsterdam` | IANA zone for date boundaries and all-day events |
| `days_back` | `1` | Include this many days before today, 0–31 |
| `days_ahead` | `21` | Exclusive end offset after today, 1–365 |
| `allow_empty` | `true` | Treat a complete empty source as authoritative and remove target events in the window |
| `http_timeout` | `30s` | Timeout per HTTP request |
| `run_timeout` | `10m` | Maximum duration of one job |
| `http_max_retries` | `3` | API retries after the first attempt, 0–10 |
| `http_retry_base_delay` | `500ms` | Initial retry backoff |
| `http_retry_max_delay` | `30s` | Maximum delay, including `Retry-After` |
| `log_level` | `info` | `debug`, `info`, `warn`, or `error` |
| `log_file` | `logs/sync.log` | Persistent append-only local log; paths resolve relative to config.json |
| `otlp_logs_endpoint` | empty (disabled) | Full OTLP/HTTP logs URL, e.g. `http://logs.example.com:9428/insert/opentelemetry/v1/logs` |

With the defaults, each job reads yesterday through the day before midnight 21 days after today. Date boundaries use the configured zone, including DST. Changes outside the selected window are not reconciled; widen `days_back` for retrospective corrections or `days_ahead` for a longer published timetable.


## Run

```sh
./magister-calendar
```

Starting the app reads the rolling date window, applies calendar changes, and exits. Token refresh happens automatically when needed. The window is controlled by `days_back`, `days_ahead`, and `timezone`.

## Continuous deployment

See [DEPLOYMENT.md](DEPLOYMENT.md) for the Woodpecker pipeline, required secrets,
SSH and sudo setup, server prerequisites, and recovery procedure.

CI builds a Linux ARMv6 executable and deploys only the executable after checksum
verification. The existing server layout, runtime configuration, service account,
cron schedule, log rotation, credentials, and persistent state remain unchanged.
Cron runs every three hours; deployment replaces the executable atomically
without pausing cron or invoking the application.

## How source changes are reconciled

Every run reads the complete configured Magister date window rather than relying on timestamps or an incremental cursor. Therefore it detects source edits, rescheduling to another day, room/teacher changes, homework/notes changes, cancellations, missing lessons, and new lessons on the next successful scheduled execution.

Stable Google event IDs are derived from school, timetable owner, and Magister appointment ID. The ID format is unchanged, so existing events are adopted without duplication. Ownership tags are no longer needed because the app manages every event in the sync window. Changed content is patched in place. If Magister assigns a new appointment ID, the new event is created and the obsolete event is removed. Cancelling and subsequently restoring a lesson handles Google's retained deleted-event IDs.

Google events are paginated and restricted to the reconciliation window. Magister is read in complete date chunks, including cancelled entries. Missing collections, missing/mismatched totals, duplicate appointment IDs within a response, invalid dates, or failed source requests abort before calendar writes.

The complete plan is built before any writes. Creates and updates finish before stale removals begin. If a write fails, remaining removals stop; completed operations remain. The next scheduled run reads both services again and converges. This is not a cross-service transaction. Setting `"allow_empty": false` provides an optional guard against clearing a window on an otherwise complete empty source response.

API requests retry transient transport errors, HTTP 429/5xx, and Google's per-user/rate-limit errors with bounded exponential backoff, jitter, and `Retry-After` support. Access tokens renew near expiry and once after an HTTP 401. Magister refresh exchanges are not blindly retried because the server can rotate the refresh token. Each replacement token is saved before subsequent API use.

## Operations and recovery

Exit codes:

| Code | Meaning |
| --- | --- |
| `0` | Successful synchronization |
| `1` | Runtime/API/storage failure or job timeout |
| `2` | Invalid configuration or local logging initialization failure |
| `130` | Interrupted by a termination signal |

Local logs always use text with key-value fields and UTC timestamps, appended directly to `log_file`, with no application console output. They include the date range, planned create/update/delete/unchanged counts, final status, and duration, without tokens or full event descriptions. Each successfully applied change also emits `Created: {DATE} {Subject}`, `Updated: {DATE} {Subject}`, or `Deleted: {DATE} {Subject}` locally and over OTLP, with structured action, date, subject, and event ID fields. Event dates use the configured timezone; all-day dates stay unchanged. Failed and unattempted changes are not logged as completed. Parent directories are created as needed; new directories use mode 0750 and files use 0640 on Unix (subject to umask). Each run opens and closes the file, so the existing server logrotate configuration works between scheduled runs. Cron failures return nonzero so the scheduler or your monitoring can alert.

If configuration cannot be loaded or the configured log file cannot be opened, a structured error is written to `logs/sync.log` in the working directory. If that fallback is also unwritable, the app exits with code 2 without console output. Startup errors before valid configuration is available cannot be exported to the configured endpoint.

`state_dir/last-run.json` records the latest sync attempt, including failures. `last-success.json` changes only after a fully applied successful sync. Monitor its `completed_at` timestamp to detect a stopped scheduler.

State/token writes use same-directory temporary files, file sync, and replacement. If a completed file cannot replace its destination, the recovery file is retained and its path is reported; preserve it, especially after a successful rotating-token exchange. State files must be on writable persistent storage. Token and key files are ordinary local files, not an encrypted vault.

If Magister revokes/expires a refresh token, the job fails with a reauthentication error. Pause cron and allow any running sync to finish. Reauthenticate through a trusted external authentication flow, then securely install the current token JSON at the configured `magister_token_file` path with the existing ownership and permissions before resuming cron. Preserve any token recovery files while investigating authentication failures. For Google 403 errors, verify the Calendar API is enabled and the service account has writer access to the exact Calendar ID. For 404, also verify the ID and sharing. The app adds no attendees and sends no invitations.

## OpenTelemetry logs

Set `otlp_logs_endpoint` in `config.json` to
`http://logs.example.com:9428/insert/opentelemetry/v1/logs` to export the existing
structured application logs directly to VictoriaLogs using OTLP/HTTP protobuf.
The supplied examples leave remote logging disabled. Set your own endpoint to
enable it; omit the setting or use an empty string for local-only logging. No collector is required.

Local file logs remain enabled, independently of OTLP. The existing deployment
uses `/var/log/magister-calendar/sync.log`; cron redirection is unnecessary.
The exporter batches records in a bounded
in-memory queue, applies the configured `log_level`, and flushes on success,
failure, or interruption before exit (up to seven seconds). Backend failures do
not change the synchronization result; local logs remain available. The queue
is not durable, so an unavailable backend can lose remote records.
Local files are retained but are not automatically replayed to the endpoint.
Exporter diagnostics and shutdown errors are logged locally to avoid recursive
export failures.

Resources include `service.name=magister-calendar` and
`host.name`; stream fields are restricted to service and host. Only existing
operational log messages are forwarded, including changed event dates and
subjects, without credentials, full event descriptions, or authentication
payloads. Keep the plaintext endpoint on the trusted LAN.

In Grafana **Explore > VictoriaLogs**, select a recent time range and query:

```logsql
service.name:="magister-calendar"
```

The logging server must expose its ingestion port and be reachable from the
machine running the cron job. This integration exports logs,
not metrics or traces. See [VictoriaLogs OpenTelemetry ingestion](https://docs.victoriametrics.com/victorialogs/data-ingestion/opentelemetry/).

## Validation

The logging integration tests exercise OTLP protobuf export, shutdown flushing, severity filtering, and local output. Validate tests, dependencies, static checks, and compilation with:

```sh
go test ./...
go mod verify
go vet ./...
go build ./cmd/magister-calendar
```

CI builds for the deployment server and verifies the executable checksum; the checks above can be run locally.

## Migration

The app reads `config.json` from its working directory and syncs immediately on startup. Commands, flags, env files, and environment overrides have been removed. Create an ignored `config.json` from the example and supply your own credential and token files. Scheduled jobs change into the configuration directory and invoke the binary without arguments; CD preserves the existing schedule.

The earlier prototype's `private/config.json` uses an older schema. Use `config.example.json` as the runtime configuration reference. Stop any old continuously running binary before enabling cron; each scheduled invocation performs one sync and exits.
