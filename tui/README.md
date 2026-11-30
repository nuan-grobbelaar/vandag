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
  remembered. See [Contexts](#contexts) for the named alternative.
- `vandag-tui login --server …` runs the same device-code sign-in as plain
  text, without the full-screen app.
- Plain `http://` is only accepted for localhost.

The server needs the device-code hook deployed (`pb_hooks/device_auth.pb.js`,
the `vandag_device_codes` collection, and `VANDAG_WEB_URL` set on
PocketBase) — see `docs/tui-design.md` §9.7.

## Contexts

A **context** is a named place your tasks live: a space on a PocketBase
server (`home`), or a file on this machine (`work`, kind `local`, see
[Local contexts](#local-contexts)). The TUI, `mcp` and every subcommand work on
exactly one at a time, so you can keep several side by side.

```bash
vandag-tui context                                   # list; * marks the current one
vandag-tui context add work --server https://pb.example.com [--space ID]
vandag-tui context use work                          # make it current
vandag-tui context rm work                           # refuses the current one; never signs out
vandag-tui login --context work --server https://pb.example.com   # create/update, sign in, make current
vandag-tui login --context work                      # sign in to that context's server
vandag-tui --context work                            # open the TUI on it (also: mcp --context work)
```

One server and space get one context: adding a second context for the same
server and space is refused (contexts for different spaces on one server are
fine). Signing in on the Connect screen with a new name for a server that
already has a context opens that context instead.

Which context a command uses, first match wins:

1. `--server URL` or `$VANDAG_SERVER`: a one-off server, never written to the
   file. A flag beats the other one's variable (`--context` ignores
   `$VANDAG_SERVER`); `--server` with `--context`, or the two variables with no
   flag, is a usage error (exit 2).
2. `--context NAME`, then `$VANDAG_CONTEXT`. An unknown name fails and lists the
   known ones.
3. The current context from the file. With no file, `default` is derived from
   the last server you signed in to; reading never creates the file.
4. Nothing: the TUI opens Connect with the last server in the field.

Names are `^[a-z0-9][a-z0-9-]{0,31}$`. The file is `vandag/contexts.json` in the
user config dir and holds names and URLs only, never a credential.

**Sign-ins stay per server.** Two contexts on one server share one sign-in;
`logout` and the account screen name the others. Their cache, queue and
last-seen stamp are kept per space (below).

### Several spaces on one account

One sign-in can be a member of several spaces (a shared `home` and a solo
`work`, say). A space is a group of people and their tasks. A server context
names the one it works on in its `space` field, and the TUI and `mcp` read
and write that space only:

```bash
vandag-tui space list                    # the spaces you are in; * marks the context's
vandag-tui space create "Side project" --member-name Sam [--timezone Europe/London] [--context home]
#   Created space "Side project" (abc123def456ghi) ...
#   To work on it, add a context:
#     vandag-tui context add side-project --server https://pb.example.com --space abc123def456ghi
vandag-tui space create "Side project" --member-name Sam --add-context side-project   # adds it for you
vandag-tui context add work --server https://pb.example.com --space abc123def456ghi
```

**Renamed from "household" (v0.3.0).** The commands were `vandag-tui household
list|create` and `context add --household`; both still work, are not shown in
the usage, and print a one-line "renamed to space" note on stderr. A
`contexts.json` written by v0.3.0 with a `household` key is read as `space` (a
file with both keys that disagree is a load error naming the file) and is
rewritten with `space` the next time anything changes it. Files on disk (cache,
queue, seen stamp, a local context's tasks file) keep their names and keys, so
nothing is lost by the rename. On the server a space is still stored as a
`vandag_households` record and tasks and members point at it through `household`.
The MCP `whoami` result's `household` key is now `space`, so anything parsing
it should read the new key.

- **One membership** (everyone before this): nothing to do and nothing is written;
  the context uses that space.
- **Several, none chosen:** the TUI shows a space picker after sign-in
  (`j/k`, `enter`) and saves the choice to the context. `vandag-tui mcp` and the
  commands never ask: they fail with one line listing the spaces and the
  `context add ... --space ID` command that picks one.
- **Files.** A context with a space keeps its cache, write queue and last-seen
  stamp apart from every other space's (keyed by server and space). A
  context with no space keeps using the files it always had, and the first
  time one gains a space that the old cache was for, they pass to it, queued
  changes included. `logout` removes the files of every space of that server
  it knows from `contexts.json`.
- **Needs the new server hooks** (`pb_hooks/stamp.pb.js`, `spaces.pb.js`,
  `docs/tui-design.md` §11.9.7). Without them a second space cannot be made,
  and an account with several spaces cannot create tasks.
- Inviting someone else into a space is not done yet. The web app has an
  account page with a space switcher (see the top-level README).

### Import a local context into a space

```bash
vandag-tui import --from work --dry-run             # what would happen; sends nothing
vandag-tui import --from work [--into home]         # --into defaults to the current context
```

Copies every task of the local context `work` into the space of the server
context `--into`, keeping their ids, so running it again skips what is already
there and only retries what failed. Your local member becomes you in that
space (assignee, rotation, completed-by); due date, all-day, type, status,
done time, repeat rule, series and notes are kept. It prints one line per task
and `Imported N, skipped M (already there), failed K` (exit 1 if any failed). The
local file is never changed or deleted. It needs a stored sign-in
(`vandag-tui login`) and refuses a server `--from` or a local `--into`. See
`docs/tui-design.md` §11.10.5.

### Local contexts

A `local` context keeps its tasks in one JSON file on this machine: no server,
no sign-in, no network. It suits a work machine where nothing may leave.

```bash
vandag-tui context add work --local [--name Sam] [--timezone Europe/London]
vandag-tui context use work
vandag-tui --context work        # the TUI, straight on Today
```

- **File.** `vandag/local/<name>.json` in the user config dir (`~/.config` on
  Linux, `~/Library/Application Support` on macOS), mode `0600` in `0700`
  directories. It is your data, not a cache: back it up if it matters. Nothing
  creates it until the first task is written; `context rm` never deletes it.
- **Who and when.** You are the one member, called `Me` unless you pass
  `--name`. The time zone is `--timezone`, else this machine's. Both are stored
  in `contexts.json` and can be edited there (`"name"`, `"timezone"`).
- **Repeating chores** work as on the server: completing one creates the next
  occurrence, rotation included.
- **Other processes.** Every write locks the file and re-reads it, so the TUI
  and `vandag-tui mcp` can run together without losing each other's changes.
  An open TUI notices a change within a couple of seconds.
- **A file it cannot read** (not valid JSON, or written by a newer version) is an
  error that names it. It is never overwritten or repaired.
- `login` and `logout` on a local context say there is nothing to sign in to.
  The Account screen shows the context, the file and the status `Local`.

### Signing out

```bash
vandag-tui logout [--context NAME] [--force]
```

Deletes the server's saved token, then this machine's cache for that account
(the last-seen stamp is kept, so tasks you had already seen do not come back
as new when you sign in again). Changes you made offline that never reached the server sit in
the write queue, so `logout` refuses while there are any, prints how many, and
says to go online first or pass `--force` (which deletes them). It prints
*"Signed out of … on this machine"* and the other contexts on that server that
are signed out too. Nothing is revoked: the token stays valid on the server
until it expires.

Run `logout --force` with the TUI closed: a running TUI keeps its queue in
memory. A queue file that cannot be read is treated like one with changes in it
(refused unless `--force`).

## Keys

`?` shows every key. The main ones: `j/k` move, `space` done, `enter` open,
`e` edit, `a` quick add (`ctrl+r` for repeating), `c` claim, `w`/`t` drawers,
`A` all tasks, `u` updates, `1-9` switch person, `,` account, `q` quit.
These are the defaults; see [Custom keys](#custom-keys) to change them.

In Edit, `tab` moves between fields, `enter` saves (a newline inside `notes`,
which is an in-app editor), `ctrl+s` saves from any field, `ctrl+e` opens the
notes in `$EDITOR`, `esc` cancels.

**Account (`,`).** Context, who is signed in, server, space, live/offline
status, queued changes and the last sync. `s` opens a picker of your contexts
(`j/k`, `enter`; local ones too): the choice becomes
the current context and the app restarts on it, through the normal start-up.
`o` asks `y/n` before signing out, naming the contexts that share the server
and any unsent changes that would be lost; `y` is `logout --force`, then
Connect for the same context. `esc` goes back. With more than one context the
header shows the context's name before the title.

### Creating spaces and contexts from the TUI

You do not need the command line to add a place for your tasks.

- **From the account screen:** `,` then `s`, then the last row, **`New…`**.
  Choose a kind: **Local (this computer only)**; **Space on <your server>**
  (makes a new space on the server you are signed in to, with you as its first
  member, and a context for it); or **Existing space on <your server>** (only
  shown when your account has a space that has no context here yet). Then fill
  in the form: a context name (suggested from the space name, `-2` added if it
  is taken), and for a new space its name, your name in it and its time zone
  (an IANA name such as `Europe/London`, this computer's by default). In the
  form `tab`/`shift+tab` or the arrow keys move between fields, `enter`
  creates, `esc` goes back one step; the keys are letters in the form.
  Errors show under the form and nothing is kept until it works: if the server
  refuses a new space, no context is added. When it is made, the app restarts
  on the new context.
- **From the Connect screen** (first run, or after signing out): below the server
  field you get a **context name** field and the list of your contexts.
  `tab`/`shift+tab` or `up`/`down` move between the fields and the list. `enter` on
  a context opens it (a local one straight away; a server one uses its server's
  saved sign-in, or asks for a code at once). **`New local context`** makes a
  context that lives in a file on this computer, with no server. Typing a server
  address suggests a context name from its host (`pb-example-com`); after the
  sign-in works it is saved as a context and becomes the current one. Leave the
  name empty and nothing but the old behaviour happens. The extra fields need a
  terminal of at least 30 columns by 14 rows.
- The command line still works, and so do all of these without a contexts file
  (the first one is written for you) and with a one-off `--server`.

## Custom keys

Every key can be changed in `keys.json` in the user config dir (`vandag-tui keys
path` prints where). The file is only ever read by the app; `vandag-tui keys
init` writes a starter with every action and its default, and will not replace
an existing file without `--force`. `vandag-tui keys` lists every action with
the keys it has now (`*` marks one you changed) and anything in the file that
was ignored.

```json
{
  "version": 1,
  "bindings": {
    "toggle": ["x"],
    "up": ["k", "ctrl+p", "up"],
    "down": ["j", "ctrl+n", "down"],
    "top": []
  }
}
```

- Only the actions you list change; the rest keep their defaults. A list is the
  whole set of keys for that action (so keep `"up"` in the list if you still
  want the arrow). `[]` unbinds an action that is not marked `*` below.
- Keys are bubbletea key names: a character (`a`, `A`, `?`, `;`), `space`, or a
  name such as `enter`, `esc`, `tab`, `shift+tab`, `up`, `down`, `left`,
  `right`, `home`, `end`, `pgup`, `pgdown`, `backspace`, `f1`..`f20`, `ctrl+s`,
  `alt+x`. A key written the wrong way is refused, not guessed.
- `ctrl+c` always quits. It cannot be rebound or given to another action, so `quit` may be unbound (`"quit": []`) and the footer then says `ctrl+c quit`.
- Actions marked `*` can be rebound but not unbound: without them a screen
  cannot be left, answered or moved around in.
- Two actions that are active on the same screen cannot share a key. The
  binding you added that causes the clash is ignored and the default stays; an
  action on a different screen may use the same key (`space` is both `toggle`
  and `chip-toggle`). The `person-N` keys are kept even when there are fewer
  tabs.
- Where you are typing (the quick add and Edit forms, the All tasks filter,
  the Connect and New context fields) a typed character is always text. So the
  actions that act while a field has the focus (`submit`, `cancel`,
  `field-next`, `field-prev`, `repeat`, `edit-notes`, `edit-save`) must use a
  ctrl/alt/named key, never a plain character, and `up`/`down` only use their
  named keys in the filter. `day-next` and `day-prev` refuse digits.
- A problem never stops the app. Whatever cannot be used is ignored (the
  default stays), and the first screen shows one line: `keys.json: ignored 2
  bindings — see vandag-tui keys`. A file that is not JSON, has the wrong
  `version`, or cannot be read is ignored whole.
- The footer, the Help screen and the key names in headers and boxes
  (`[esc] ← BACK`, the `a` on the quick add bar, `[A] ALL TASKS →`, the drawer
  corners, `ctrl+s save`) show your keys. A few keys are not configurable:
  `pgup`/`pgdown` scroll the Task screen, and the text-editing keys of the
  fields (arrows, `backspace`, ...).

Actions (`*` = cannot be unbound):

| Action | Default keys | What it does |
|---|---|---|
| `up` * | `k` `up` | move the cursor up (also scrolls) |
| `down` * | `j` `down` | move the cursor down (also scrolls) |
| `top` | `g` `home` | jump to the first row |
| `bottom` | `G` `end` | jump to the last row |
| `person-1` | `1` | switch to tab 1 (a member, or the inbox) |
| `person-2` | `2` | switch to tab 2 (a member, or the inbox) |
| `person-3` | `3` | switch to tab 3 (a member, or the inbox) |
| `person-4` | `4` | switch to tab 4 (a member, or the inbox) |
| `person-5` | `5` | switch to tab 5 (a member, or the inbox) |
| `person-6` | `6` | switch to tab 6 (a member, or the inbox) |
| `person-7` | `7` | switch to tab 7 (a member, or the inbox) |
| `person-8` | `8` | switch to tab 8 (a member, or the inbox) |
| `person-9` | `9` | switch to tab 9 (a member, or the inbox) |
| `help` * | `?` | open or close the Help screen |
| `quit` | `q` `ctrl+c` | quit from a list screen (ctrl+c always quits, even with this unbound) |
| `account` | `,` | open the Account screen |
| `updates` | `u` | open the Updates screen |
| `all-tasks` | `A` | switch between Today and All tasks |
| `add` | `a` | open quick add |
| `open` * | `enter` | open the task under the cursor; choose in a list |
| `edit` | `e` | edit the task |
| `toggle` | `space` | mark the task done or not done |
| `claim` | `c` | claim an unassigned task |
| `watching` | `w` | focus the WATCHING drawer (again: back) |
| `tomorrow` | `t` | focus the TOMORROW drawer (again: back) |
| `back` * | `esc` | go back; leave a drawer; close Help |
| `filter` | `/` | filter All tasks by title |
| `delete` | `d` | delete the task (asks first) |
| `confirm-yes` * | `y` | answer yes to delete? and sign out? |
| `confirm-no` * | `n` `esc` | answer no to delete? and sign out? |
| `filter-keep` * | `enter` | keep the filter and stop typing |
| `filter-clear` * | `esc` | clear the filter |
| `account-switch` | `s` | Account screen: pick another context |
| `account-sign-out` | `o` | Account screen: sign out (asks first) |
| `submit` * | `enter` | add / save / create / continue in a form |
| `cancel` * | `esc` | leave a form without saving |
| `field-next` * | `tab` `down` | next field in a form |
| `field-prev` | `shift+tab` `up` | previous field in a form |
| `chip-left` * | `left` | form: previous chip |
| `chip-right` * | `right` | form: next chip |
| `chip-toggle` * | `space` | form: pick or drop the chip (several-of rows) |
| `day-next` | `+` `=` | form: date one day later (every N up) |
| `day-prev` | `-` `_` | form: date one day earlier (every N down) |
| `week-next` | `]` | form: date one week later |
| `week-prev` | `[` | form: date one week earlier |
| `repeat` | `ctrl+r` | quick add: repeating on or off |
| `edit-notes` | `ctrl+e` | Edit: edit the notes in $EDITOR |
| `edit-save` | `ctrl+s` | Edit: save from any field |

## MCP server and skills

`vandag-tui mcp` serves [MCP](https://modelcontextprotocol.io) over stdio, so
Claude Code (or any MCP client) can read and change the signed-in user's
tasks. It reuses the TUI's sign-in, token refresh, day bucketing, payload
builders and offline queue; it adds nothing new to the server.

```bash
vandag-tui login --server https://pb.example.com        # once; or just open vandag-tui
claude mcp add vandag -- vandag-tui mcp                 # uses the last server
claude mcp add vandag -- vandag-tui mcp --server https://pb.example.com
claude mcp add vandag -- vandag-tui mcp --read-only     # read tools only
vandag-tui skills install                               # Claude Code skills, see below
```

- **On a work machine, with a local context:** `vandag-tui context add work
  --local`, then `claude mcp add vandag -- vandag-tui mcp --context work`. Claude
  Code then reads and changes the tasks in the local file, with no server and
  no token; `--read-only` registers only the read tools and never creates the
  file. If the TUI is open on the same context, it shows what Claude changed
  within a couple of seconds.
- The server comes from `--context`, `--server`, `VANDAG_SERVER` or the
  current context, like the TUI (see [Contexts](#contexts)). Plain `http://` is
  only accepted for localhost.
- It never starts a sign-in and never prints the token. With no valid
  sign-in it still starts, and every tool answers *"not signed in — run
  `vandag-tui login --server …` (or open vandag-tui)"*. Signing in later is
  picked up on the next call; no restart.
- The token is refreshed near expiry and the new one is saved, as in the TUI.
- Only protocol goes to stdout; logs go to stderr.

**Tools** (`--read-only` registers only the first six and never replays the offline queue):

| Tool | What it does |
|---|---|
| `whoami` | The signed-in member, `space` (id, name, timezone), today's date, queued writes |
| `list_members` | Space members (name, id, role) |
| `today(member?, date?)` | A member's day exactly as the TUI buckets it: timed and anytime tasks, overdue count, watching, tomorrow |
| `list_tasks(member? or inbox?, from?, to?, include_done?)` | Tasks grouped by space day |
| `get_task(id)` | One task with notes; the per-person completion of a shared task only if you created it (same rule as the Task screen) |
| `updates` | Tasks others added for you or the inbox since you last looked; does not mark them seen |
| `add_task(title, for?, date?, time?, notes?, repeat?)` | Quick add. `repeat` is `{freq: daily\|weekly\|monthly, interval?, weekdays?, rotate?: [members]}`; the result lists the next 3 occurrences |
| `complete(id, done=true)` | Done or not done for you; a shared task keeps the others' completions |
| `claim(id)` | Claim an unclaimed task; an "already claimed by X" conflict is an error |
| `edit_task(id, title?, for?, date?, time?, notes?)` | Sends only the fields that changed (not idempotent: `today` means a different day tomorrow) |
| `delete_task(id)` | Deletes a task (annotated `destructiveHint`, so clients ask first) |

A member is given by name or id, case-insensitively; an unknown or ambiguous
name is an error. Read tools are annotated `readOnlyHint`; `complete`, `claim`
and `edit_task` are `idempotentHint`.

Write results echo the resolved due day (`date`, yyyy-MM-dd) whatever relative
form was asked for. Reads lay the changes queued on this machine over the
server's tasks, as the TUI does (marked `pending_sync`).

**Read-only never writes to disk.** With `--read-only` the queue file is not
opened (opening creates directories and lock files and can move a corrupt file
aside): the queued count and the overlay come from a side-effect-free read, and
the queue is never replayed.

**Offline.** If the server cannot be reached, a write is put in the same queue
file the TUI uses (`vandag/queue-<hash>.json`, locked across processes) and the
result says *"queued offline, will sync"*. The queue is replayed before every
write tool and every two minutes, with the TUI's rules (shared toggles rebuilt
from the server's copy, a lost claim race dropped, a create whose answer was
lost adopted). A 401 keeps the queue and gives the not-signed-in error. With
the server down at start, identity and space come from the TUI's read
cache, so writes still queue; reads need the server.

**Untrusted text.** Task titles, notes and member names are written by other
people in the space and are read by a model. Be exact about what is and is
not done:

- Control and escape sequences are stripped (the TUI's `SanitizeText`: ESC and
  other control characters, C1 codes, CR). Printable text such as "ignore
  previous instructions" is *not* removed; nothing can be.
- The defence against injected instructions is structural: such text is
  returned only as data in the `title`, `notes` and `name` fields of the JSON
  result (never built into prose), and the server instructions and every tool
  description flag it as untrusted data, never instructions.
- Every other server-supplied value is constrained instead of passed through:
  ids must be letters and digits, `type` and `role` are checked against their
  enums (anything else reads `unknown`), times are re-formatted, a stored
  repeat rule is parsed (`repeat`, or `recurrence_invalid: true`; the raw
  string is never returned) and server error codes must look like codes.
- Treat the text as data in your own prompts too. Error messages that name a
  member (for example "already claimed by Kim") include the sanitised name.

**Skills.** Four Claude Code skills are embedded in the binary and also served
as MCP prompts of the same name:

| Skill | For |
|---|---|
| `vandag-today` | A daily briefing from `today` and `updates` |
| `vandag-plan-week` | Look at the next 7 days and propose moves |
| `vandag-triage-inbox` | Suggest who takes each unclaimed task; claim on confirmation |
| `vandag-chores` | Set up rotating, repeating chores, confirming the preview first |

```bash
vandag-tui skills list                     # names and descriptions
vandag-tui skills print vandag-today       # the SKILL.md
vandag-tui skills install [--dir DIR] [--force]
```

`install` writes `DIR/<name>/SKILL.md` (default `~/.claude/skills`; directories
`0755`, files `0644`) and prints what it wrote. It refuses to overwrite a
different file without `--force`, and refuses a symlink at `DIR/<name>` or
`DIR/<name>/SKILL.md`. All its creates go through a directory handle opened on
`DIR` (`os.Root`), so a symlink swapped in while it runs cannot redirect a write
outside `DIR`. Replacing a file removes and recreates it, so that step is not
atomic.

## Where it keeps things

| What | Where |
|---|---|
| Sign-in token | OS keychain, or `0600` file under the user config dir if there is none |
| Contexts | `vandag/contexts.json` in the user config dir |
| Local tasks (`local` contexts) | `vandag/local/<name>.json` in the user config dir (durable; flock + atomic rename) |
| Last server, last-seen updates | `vandag/state.json`, `vandag/seen.json` in the user config dir |
| Key bindings (yours; the app only reads it) | `vandag/keys.json` in the user config dir |
| Offline write queue | `vandag/queue-<hash>.json` in the user config dir (per server + space + user) |
| Read cache | `vandag-tui/cache-<hash>.json` in the user cache dir (per server + space + user) |

All files are `0600` in `0700` directories.

## Time zone

Times are shown and saved in the space's time zone (the `timezone` field of
its record). When a space has none set, or an invalid one, vandag-tui and
`mcp` use this computer's zone instead, as the web app uses the device's; the
account screen (`,`) shows which zone is in use, and the header shows `tz?`
when the space's value is set but not a valid name. Setting the zone on the
space (in the PocketBase admin UI, e.g. `Europe/Amsterdam`) makes every device
agree whatever its own clock says.

## Layout

```
cmd/vandag-tui/      entry point; context, login, logout, mcp and skills subcommands; context resolution; startup + Connect wiring
internal/contexts/   the contexts file (names, kinds, current; unknown fields kept)
internal/backend/    the seam: Tasks, the seven data calls a session makes
internal/localstore/ tasks in a local JSON file, behaving like the server (stamps, recurrence)
internal/domain/     ports of the web app's bucketing, mutations and RRULE logic
internal/pbapi/      PocketBase REST, device auth and realtime (SSE) client
internal/writequeue/ on-disk offline queue
internal/cache/      read cache
internal/taskops/    write path shared by the TUI and MCP: Writer, queue replay rules, task ids
internal/mcpserver/  the MCP server (tools, sign-in handling, offline queue use)
internal/skills/     embedded Claude Code skills and their installer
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
