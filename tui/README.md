# vandag-tui

A terminal client for vandag, built with bubbletea, lipgloss and bubbles.
It talks to the same PocketBase backend as the web app. The full spec is
[`../docs/tui-design.md`](../docs/tui-design.md).

## Install (Homebrew, private repo over https)

The formula lives in the `nuan-grobbelaar/tap` tap and builds from source,
fetching this repo over **https**. While the repo is private, git needs your
GitHub credentials in the macOS keychain first, because Homebrew runs git
without prompting:

1. Create a fine-grained personal access token on GitHub with read-only
   **Contents** access to `nuan-grobbelaar/vandag` (and `homebrew-tap` if
   that is private too).
2. Store it once by cloning over https; use the token as the password when
   asked, and the macOS keychain (`osxkeychain`) remembers it:
   ```bash
   git clone https://github.com/nuan-grobbelaar/vandag.git /tmp/vandag-auth-check && rm -rf /tmp/vandag-auth-check
   ```
3. Tap over https and install:
   ```bash
   brew tap nuan-grobbelaar/tap https://github.com/nuan-grobbelaar/homebrew-tap.git
   brew install nuan-grobbelaar/tap/vandag-tui
   vandag-tui --version
   ```

Upgrades: `brew upgrade vandag-tui`. Without Homebrew: `make tui-install` from
the repo root.

## Run

```bash
go run ./cmd/vandag-tui --demo                    # built-in sample data, no server
go run ./cmd/vandag-tui --server https://pb.example.com
```

- With no saved sign-in, the app opens on the **Connect** screen: enter your
  PocketBase server URL, then approve the code it shows in your browser (on
  the web app's `/link` page). The TUI never asks for a password.
- `--server` can also come from `VANDAG_SERVER`; the last server used is
  remembered.
- `vandag-tui login --server …` runs the same device-code sign-in as plain
  text, without the full-screen app.
- Plain `http://` is only accepted for localhost.

The server needs the device-code hook deployed (`pb_hooks/device_auth.pb.js`,
the `vandag_device_codes` collection, and `VANDAG_WEB_URL` set on
PocketBase) — see `docs/tui-design.md` §9.7.

## Keys

`?` shows every key. The main ones: `j/k` move, `space` done, `enter` open,
`e` edit, `a` quick add (`ctrl+r` for repeating), `c` claim, `w`/`t` drawers,
`A` all tasks, `u` updates, `1-9` switch person, `q` quit.

## Where it keeps things

| What | Where |
|---|---|
| Sign-in token | OS keychain, or `0600` file under the user config dir if there is none |
| Last server, last-seen updates | `vandag/state.json`, `vandag/seen.json` in the user config dir |
| Offline write queue | `vandag/queue-<hash>.json` in the user config dir (per server + user) |
| Read cache | `vandag-tui/cache-<hash>.json` in the user cache dir |

All files are `0600` in `0700` directories.

## Layout

```
cmd/vandag-tui/      entry point, login subcommand, startup + Connect wiring
internal/domain/     ports of the web app's bucketing, mutations and RRULE logic
internal/pbapi/      PocketBase REST, device auth and realtime (SSE) client
internal/writequeue/ on-disk offline queue
internal/cache/      read cache
internal/ui/         root model, screens, widgets, keymap, demo data
```

## Test

```bash
go test -short ./...   # quick (~15 s): layout sweeps are sampled
go test ./...          # full, includes exhaustive size sweeps (a few minutes)
go vet ./...
```

`internal/domain/rrule_expected_test.go` is generated from the web app's
`rrule`/`date-fns-tz` and the hook's own code:
from the repo root, after `npm install`, run
`TZ=UTC node tui/internal/domain/testdata/gen_rrule.cjs > tui/internal/domain/rrule_expected_test.go`.
