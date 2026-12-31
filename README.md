<!--
Copyright © 2026 Michael Shields

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# trackage

A CLI and Go library that tracks parcels across multiple shipping providers
behind a single interface. Supports Shippo, EasyPost, 17Track, TrackingMore, and
USPS Informed Visibility.

## Install

```
go install msrl.dev/trackage/cmd/trackage@latest
```

A commit that passes CI while still the tip of main is tagged `v0.YYYYMMDD.N`
([GitCalVer](https://gitcalver.org)), so `@latest` is a tested commit at or near
the tip of main.

## Quick start

```sh
# Save your API key to the OS keychain (no-echo prompt on a TTY).
trackage login shippo

# Track a package.
trackage track --backend=shippo 9400111899223067387543
```

`login` writes the key to your OS keychain via the matching docker credential
helper (`docker-credential-osxkeychain` on macOS, `-secretservice` on Linux,
`-wincred` on Windows). If the helper isn't installed, or you want a different
storage mechanism, see [Credentials](#credentials) — env var, config-file
plaintext, and explicit helper overrides all work.

Write `default_backend = "shippo"` to `$XDG_CONFIG_HOME/trackage/config.toml` to
skip `--backend=` on every call.

Other commands:

```sh
trackage track 1Z… 1Z…        # look up several numbers in one run
trackage track --json …       # machine-readable output, one object per number
trackage carriers             # canonical carriers and how each backend names them
trackage backends             # supported backends and their API-key env vars
trackage detect 1Z999…        # try the local carrier detector on a number
```

Set `TRACKAGE_TRACE=1` to dump the raw HTTP request and response (curl-style) to
stderr for any upstream API call. Every credential-bearing header is redacted:
`Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, and each
backend's own auth header (17Track's `17token`, TrackingMore's
`Tracking-Api-Key`). So are the `username`, `password`, `access_token`, and
`refresh_token` fields in the bodies of the USPS Informed Visibility login.
Everything else in a body is printed, including the parcel's data and the text
of an error reply. Stdout is unchanged, so `--json | jq …` keeps working with
tracing on.

Pass `--carrier=<id>` to force a carrier hint. Omitted, trackage detects the
carrier from the tracking number's format when it can (UPS `1Z…`, USPS IMpb,
FedEx 12/15-digit, DHL Express 10–11-digit, and any
[UPU S10](<https://en.wikipedia.org/wiki/S10_(UPU_standard)>) national number),
and otherwise lets the backend auto-detect. Shippo requires an explicit carrier
and will error if neither the detector nor the caller supplies one.

### USPS letters and flats

The `usps_iv` backend tracks letters and flats by Intelligent Mail barcode. Pass
all the digits of the printed barcode without spaces, including the routing ZIP
Code at the end if it has one: 20, 25, 29, or 31 digits.

```sh
trackage login usps_iv        # asks for username:password
trackage track --backend=usps_iv 0024310753219160736237660321839
```

To look up several pieces, pass all their barcodes in one run, which signs in to
USPS once. USPS can reject the sign-ins of many runs in quick succession.

The backend needs a USPS
[Business Customer Gateway](https://gateway.usps.com/eAdmin/view/signin) account
that holds the Informed Visibility (IV-MTR) service as its Business Service
Administrator (BSA) or a BSA delegate, and it has these limits:

- It returns scans only for mail whose Mailer ID the account owns or has been
  delegated, and only for 30 days after each scan.
- `delivered` means that USPS inferred delivery from the carrier's route, and
  appears only for mail submitted with electronic documentation. Other mail
  stays `in_transit` after its last sortation scan.
- USPS gives scan times without a UTC offset. trackage adds the offset of the
  facility's time zone, which it finds from the facility's ZIP Code. If it
  cannot, as for overseas military mail, the default output marks the time
  `local` and `--json` leaves the offset out.
- It does not return Business Reply Mail.
- `unknown` means that USPS returned no data. The piece may not have been
  scanned yet, or the barcode may be incomplete, or the USPS lookup may have
  timed out, so try again later.

## Library

```go
package main

import (
    "context"
    "fmt"

    "msrl.dev/trackage"
    "msrl.dev/trackage/backend/easypost"
)

func main() {
    t := easypost.New(easypost.Config{APIKey: "…"})
    r, err := t.Track(context.Background(), trackage.CarrierUSPS, "EZ1000000001")
    if err != nil {
        panic(err)
    }
    fmt.Println(r.Status, r.Description)
}
```

Every backend implements the same `trackage.Tracker` interface. Adapters live
under `backend/shippo`, `backend/easypost`, `backend/seventeentrack`,
`backend/trackingmore`, and `backend/uspsiv`.

## Credentials

trackage resolves a backend's API key from the first source that fires, in this
order:

1. `--api-key` flag
2. `<BACKEND>_API_KEY` env var (`SHIPPO_API_KEY`, `EASYPOST_API_KEY`,
   `SEVENTEENTRACK_API_KEY`, `TRACKINGMORE_API_KEY`, `USPS_IV_API_KEY`)
3. `creds_store` in `config.toml` — shells out to
   [`docker-credential-<store>`](https://github.com/docker/docker-credential-helpers)
   with the URL `https://trackage.invalid/<backend>`. The same helpers Docker,
   Podman, and ko use (`osxkeychain`, `secretservice`, `pass`, `wincred`, etc.)
   work verbatim. **If `creds_store` is unset**, trackage auto-picks one by OS —
   `osxkeychain` on macOS, `secretservice` on Linux, `wincred` on Windows — and
   silently falls through to rung 4 when that helper isn't installed.
4. `api_keys.<backend>` in `config.toml` (plaintext)

For `usps_iv`, the API key is the Business Customer Gateway sign-in written as
`username:password`. The password may contain colons; the username may not.

To stash a key in your OS keychain (set `creds_store` explicitly to override the
per-OS default), run:

```sh
trackage login shippo          # prompts without echo on a TTY
echo "$KEY" | trackage login shippo   # accepts piped input for scripting
trackage logout shippo         # idempotent; no error if not logged in
```

Pass `--creds-store=<name>` to either command to override the config value for a
single invocation. Both commands shell out to the helper named in `creds_store`,
using the synthetic URL `https://trackage.invalid/<backend>`.

## Status model

trackage normalizes every backend's status enum into five canonical values:
`pending`, `in_transit`, `delivered`, `exception`, `unknown`. Backend-specific
detail is preserved on `Tracking.Substatus` (verbatim string) and `Tracking.Raw`
(the upstream JSON, untouched). See [docs/design.md](docs/design.md) for why the
enum is small and where the load-bearing edges are.

## Development

```sh
make build           # go build ./...
make test            # go test -race ./...
make coverage-check  # enforce 100% statement coverage
make lint            # gofumpt + golangci-lint + bun fmt on Markdown
make fmt             # apply gofumpt + bun fmt
```

`make lint` and `make fmt` depend on `bun-install`, which runs
`bun install --frozen-lockfile` on every `make` and changes nothing when the
install is current. It installs the Bun that `package.json` pins for this
platform in its `@oven/bun-*` entry, so `bun fmt` formats the same way
everywhere. The install runs the pinned Bun when `node_modules` already holds it
at that version, and otherwise a `bun` on `PATH` outside `node_modules`, which
the first install in a checkout therefore needs. Before it installs, make checks
that `package.json` has an entry for this platform and that `packageManager`
names its version. A build whose binary does not run fails with a message to
remove its `package.json` and run make again, then `bun pm cache rm` if that
fails; make does not repair it. The install's report goes to stderr.

Cross-cutting conventions follow
[shields/right-answers](https://github.com/shields/right-answers).
Project-specific design notes are in [docs/design.md](docs/design.md);
per-backend research lives under [`docs/research/`](docs/research/).
[`AGENTS.md`](AGENTS.md) is the short agent-facing pointer.
