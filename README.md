# treblle

A CLI for the [Treblle Platform](https://treblle.com) API.

This is a first version, deliberately small: it authenticates, remembers a
workspace, reads the APIs in it along with their endpoints and the requests they
logged, and uploads and scores their OpenAPI specifications. The layering
underneath (profiles, transport, rendering) is built so further commands are
additive.

## Install

```bash
go install github.com/Treblle/cli/cmd/treblle@latest
```

Or build from a checkout:

```bash
make build      # -> ./bin/treblle
make install    # -> $GOPATH/bin/treblle
```

## Getting started

```bash
treblle auth login     # paste a personal access token
treblle configure      # choose a workspace
treblle apis list
treblle requests list --api api_xxx
treblle endpoints list --api api_xxx
treblle governance design-time --api api_xxx
```

### Creating a token

`treblle auth login` prints the link, but two details are easy to miss and both
prevent the token from working:

- **Set the app to `platform`.** A token scoped to another Treblle app
  authenticates successfully but carries no permissions here, so every command
  fails with `403`. `treblle auth login` checks this and refuses a wrong-scoped
  token rather than saving it.
- **Multi-factor authentication must be enabled** on your account, or token
  creation is silently refused.

Choosing **Never** for the expiry means you never have to repeat this.

## Commands

| Command | Description |
|---|---|
| `treblle auth login` | Authenticate with a personal access token |
| `treblle auth status` | Show the active profile, user, app scope and token expiry |
| `treblle configure` | Authenticate if needed, then choose and save a workspace |
| `treblle apis list` | List the APIs in the active workspace |
| `treblle apis get <id>` | Show one API |
| `treblle requests list --api <id>` | List the requests logged for an API |
| `treblle requests get <id> --api <id>` | Show one logged request |
| `treblle endpoints list --api <id>` | List the endpoints discovered for an API |
| `treblle endpoints get <id> --api <id>` | Show one endpoint |
| `treblle specs list --api <id>` | List the specifications uploaded to an API |
| `treblle specs get <id> --api <id>` | Show one specification |
| `treblle specs upload <file> --api <id>` | Upload an OpenAPI specification |
| `treblle governance design-time --api <id>` | Score the uploaded specification |
| `treblle governance run-time --api <id>` | Score the observed traffic |

### `apis list`

```bash
treblle apis list
treblle apis list --search billing --sdk laravel
treblle apis list --sort -requests --limit 50
treblle apis list --all -o json | jq '.data[].attributes.name'
```

Sorts: `name`, `score`, `issues`, `requests`, `latency`, `created`, `updated`,
`last-request`. Prefix with `-` for descending.

The table shows a summary. `-o json` returns the API response unchanged, which
includes fields the table omits — among them `api_key`, which is why it is never
rendered into the table.

The API caps a page at 100 results, so use `--all` rather than a large `--limit`
to fetch everything.

### `requests list`

Requests are scoped per API, so `--api` is required — get an id from
`treblle apis list`.

```bash
treblle requests list --api api_xxx
treblle requests list --api api_xxx --method POST --status 500,4xx
treblle requests list --api api_xxx --period hour,24 --sort -latency
treblle requests list --api api_xxx --all -o json | jq '.data[].attributes.path'
```

| Flag | Filter |
|---|---|
| `--search` | request path, at least 3 characters |
| `--status` | status code — comma-separated, and `4xx`-style classes are accepted |
| `--method` | HTTP method, comma-separated |
| `--endpoint` | endpoint id, comma-separated |
| `--period` | time period, as `unit,value` — `minute`, `hour`, `day`, `week` or `month` (for example `hour,24`) |
| `--user` | external user id |

Sorts: `created`, `path`, `method`, `endpoint`, `latency`, `threat`, `device`,
`location`. Prefix with `-` for descending. These differ from `apis list`'s
sorts, because the two endpoints accept different fields.

The endpoint declares no default order, so the CLI sends `--sort -created`
unless you choose another — a request log in arbitrary order is not much use.

The table shows a summary. `-o json` returns the API response unchanged, which
includes `ip_address` and `external_user_id` — the reason neither is rendered
into the table, where a request log would otherwise put end-user PII on a shared
screen.

> **`api/openapi.json` drifts from the API in a few places**, so the request and
> endpoint commands are written against the platform's controllers instead:
>
> - Filter names are `filter[http_codes]` and `filter[endpoints]`, not the
>   singular forms the spec documents. The API ignores an unrecognised filter
>   rather than rejecting it, so the documented names would return an unfiltered
>   list that looks filtered.
> - `formatted_load_time` and `formatted_response_size` are typed as strings but
>   arrive as `{value, unit, is_good}` objects.
> - The spec lists no filters on the requests collection; the controller accepts
>   the full set above.
>
> Several filters also fail silently on a value they cannot parse — a malformed
> `--period`, a search below the minimum length, an unrecognised metrics window —
> so the CLI validates those before sending rather than letting the API return
> everything as if it had filtered.

### `requests get`

```bash
treblle requests get req_xxx --api api_xxx
treblle requests get req_xxx --api api_xxx -o json | jq '.data.attributes.request.headers'
```

The detail view shows the request's identity and timing, including `ip_address`
and `external_user_id` — unlike the list, where those would be incidental PII
across a screenful of rows, here you named the record and its origin is the
point of the view.

What it does not print is the captured traffic itself: `request_data`,
`request`, `response`, `server`, `queries`, `security_data` and `log_file`.
Those routinely carry `Authorization` headers, cookies and request bodies, so
they are left to `-o json`.

### `endpoints list`

```bash
treblle endpoints list --api api_xxx
treblle endpoints list --api api_xxx --zombie
treblle endpoints list --api api_xxx --period day,7 --sort -requests
treblle endpoints list --api api_xxx --all -o json | jq '.data[].attributes.path'
```

| Flag | Filter |
|---|---|
| `--search` | endpoint path |
| `--method` | HTTP method, comma-separated |
| `--in-docs` | only endpoints in the docs (`--in-docs=false` for those excluded) |
| `--has-problems` | only endpoints with problems (`--has-problems=false` for those without) |
| `--zombie` | only zombie endpoints — no traffic in 30 days |

Sorts: `path`, `rpm`, `requests`, `latency`, `created`, `updated`. Prefix with
`-` for descending. A third distinct set: `latency` maps to `average_load_time`
here and to `load_time` on requests.

`--period` sets the window that request counts and load times are measured over,
defaulting to the last 90 days. It is not a row filter — it changes the numbers,
not which endpoints are listed. The API recognises a fixed set of windows
(`minute,1`, `minute,5`, `hour,1`, `hour,24`, `hour,48`, `hour,72`, `day,1`
through `day,180`, `week,1`, `week,2`, `month,1` to `month,3`) and silently
falls back to 90 days for anything else, so the CLI rejects an unrecognised one.

### `endpoints get`

```bash
treblle endpoints get ep_xxx --api api_xxx
treblle endpoints get ep_xxx --api api_xxx --period day,7
treblle endpoints get ep_xxx --api api_xxx -o json | jq '.data.attributes.request_schema'
```

The detail view shows a summary with period-over-period changes. The request and
response schemas and the traffic sparkline (`graph_data`) run to kilobytes each
and are left to `-o json`.

### `apis get`

```bash
treblle apis get api_xxx
treblle apis get api_xxx -o json | jq '.data.attributes.api_key'
```

As with the list, `api_key` is not printed — a detail view is as likely to end
up on a shared screen or in a pasted log. It stays reachable through `-o json`.

### `specs list` / `specs get`

```bash
treblle specs list --api api_xxx
treblle specs list --api api_xxx --sort -score
treblle specs get spec_xxx --api api_xxx
```

Newest first. Sorts: `file`, `version`, `created`, `source`, `score`,
`uploader`. A specification still being generated is not listed until it
completes, and a generated one has no uploader.

### `specs upload`

```bash
treblle specs upload openapi.yaml --api api_xxx
treblle specs upload openapi.json --api api_xxx --yes      # no prompt, for CI
```

Accepts `.json`, `.yaml` and `.yml` up to 15 MB. The upload **adds a version**
rather than replacing anything — the API rejects a version it already holds. The
version comes from `info.version` in the document and must read as `1.0.0` or
`v1`.

This is the one command that writes, so it confirms first. Without a terminal it
refuses rather than proceeding, the same way `configure` refuses to guess a
workspace: pass `--yes` in a pipeline to be explicit about it.

Only the extension and the file size are checked locally, purely to avoid
sending 15 MB the API will reject. Everything about the document — the OpenAPI
version, `info.title`, the `info.version` format — is left to the API, whose
rejections already carry a usable message and detail.

Uploading queues a governance run, so the new score is not readable immediately.

### `governance design-time` / `governance run-time`

Governance is two reports, not one: **design-time** scores the uploaded
specification, **run-time** scores the traffic Treblle has observed. The API
keeps them as separate endpoints, so the CLI keeps them as sibling subcommands.

```bash
treblle governance design-time --api api_xxx
treblle governance design-time --api api_xxx --tests
treblle governance design-time --api api_xxx --spec-version 1.2.0

treblle governance run-time --api api_xxx
treblle governance run-time --api api_xxx --period day,30 --tests
```

Both print the overall grade, then a per-category breakdown with a count of
tests that did not pass. `--tests` lists those findings in full, with the reason
and remediation the report attaches to each.

```
Grade:         C
Score:         72.5%
Spec version:  2
Uploaded:      2d ago

┌───────────────┬───────┬───────┬───────┬─────────┐
│CATEGORY       │GRADE  │SCORE  │TESTS  │FAILING  │
├───────────────┼───────┼───────┼───────┼─────────┤
│Security       │D      │50%    │2      │1        │
│Documentation  │A      │95%    │2      │1        │
└───────────────┴───────┴───────┴───────┴─────────┘
```

An API that has never been scored is not an error: both endpoints answer with a
zero score and an `F`. The CLI says so rather than reporting that as a real
failing grade.

`run-time --period` takes any `unit,value` and defaults to `day,7`. Note this is
the free-form filter, unlike `endpoints --period`, which the API matches against
a fixed set.

### Failing a build on the score

`--fail-under` turns either report into a build step. Both commands accept it:

```bash
treblle governance design-time --api api_xxx --fail-under 80 --tests
treblle governance run-time --api api_xxx --fail-under 90 --period day,30
```

The threshold is a percentage against the overall score, and it is *under*: a
score exactly on the threshold passes. Grades are deliberately not accepted —
the API documents `grade` as an unconstrained string, so an ordering of the
letters would be the CLI inventing a contract it cannot check.

**An API that was never scored fails the gate**, even at `--fail-under 0`.
Design-time answers an API with no uploaded specification with a zero score and
an `F`; run-time answers a window with no governance runs the same way. Passing
those would defeat the point, since they are exactly the states a pipeline is
trying to catch. Note the consequence for run-time: a freshly deployed API with
a short `--period` legitimately has no data yet, and will fail.

The report is printed before the verdict, so a failing gate still leaves the
score and the categories behind it in the log. `-o json` is unaffected: stdout
stays parseable whether the gate passed or failed, and the verdict goes to
stderr and the exit code.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | The command failed — no credentials, no workspace, a bad flag, a network or API error |
| `2` | A governance threshold was not met |

`2` exists so a pipeline can tell a verdict about the API from a fault in the
run: a `--fail-under` breach is a real result and should fail the build, while an
expired token failing the same step means the build never got an answer at all.
Nothing but `--fail-under` returns `2` today.

## Configuration

Two files under `~/.treblle`, split so the secret can carry a stricter mode:

```yaml
# ~/.treblle/config.yaml  (0644)
default:
  base_url:     https://api.treblle.com/v1
  identity_url: https://auth.treblle.com
  workspace:    wsp_xxx
  output:       table
```

```yaml
# ~/.treblle/credentials.yaml  (0600)
default:
  token:      "..."
  expires_at: null    # null means the token never expires
  app:        platform
```

`credentials.yaml` is written `0600`, and the CLI refuses to read it if it is
readable by anyone else.

### Profiles

Profiles work like the AWS CLI's. Each is a named block in both files, selected
with `--profile`, `TREBLLE_PROFILE`, or defaulting to `default`.

```bash
treblle configure --profile staging
treblle apis list --profile staging
```

### Environment variables

These override the files entirely, so CI needs no `~/.treblle` at all:

| Variable | Purpose |
|---|---|
| `TREBLLE_TOKEN` | Personal access token |
| `TREBLLE_WORKSPACE` | Workspace id |
| `TREBLLE_BASE_URL` | API base URL |
| `TREBLLE_PROFILE` | Profile to use |
| `TREBLLE_CONFIG_DIR` | Config directory (default `~/.treblle`) |

### Non-interactive use

With no terminal attached the CLI never prompts. `auth login` reads the token
from stdin, and `configure` requires `--workspace` instead of showing a
picker:

```bash
echo "$TREBLLE_PAT" | treblle auth login
treblle configure --workspace wsp_xxx
```

## Development

```bash
make check    # fmt, vet, test, verify-spec
make test
make build
```

`api/openapi.json` is a synced copy of the platform repository's spec.
`make verify-spec` checks that every route the CLI calls still exists in it, so
an upstream rename fails in CI rather than in someone's terminal. Refresh it
with `make sync-spec` (set `PLATFORM_REPO` if the checkout is not at `../platform`).

## Authentication roadmap

Login goes through a `LoginStrategy` interface with one implementation today
(paste). A browser-based loopback flow is the intended second implementation; it
needs two endpoints on the identity service, and the seam exists so adding it
changes no commands, no config format, and no client code.
