# Muxoo-Bot

<p align="center">
  <img src="docs/appicon.png" width="72" alt="Muxoo-Bot"/>
</p>

**WorkBuddy Account Pool & Gateway Console** — a cross-platform desktop app (macOS / Windows / Linux) for CodeBuddy account pool management with an OpenAI-compatible gateway.

> Aggregate multiple official accounts into a local account pool and serve them through a unified gateway at `/v1/chat/completions`. Account rotation, credential keep-alive, and daily credit check-ins are fully automated.

**Tech Stack**: Wails v3 (beta.23) + Go 1.25 · React 18 + TypeScript + Vite · Zustand

**Current Version**: v1.0.23

**Project**: <https://github.com/liu3055/Muxoo-Bot>

**Downloads**: grab the latest build for your platform from the [Releases page](https://github.com/liu3055/Muxoo-Bot/releases/latest).

> Muxoo-Bot is an independently maintained release: the in-app "Check for updates" only tracks this repository, so upstream releases never overwrite this build.

[简体中文](README.md) | English

---

## What's New

### v1.0.23

**Fix: accounts authorized via the official-client QR channel were missing from the account list**

- Credentials saved through Add account → Official client (wbcreds) were not merged into the account
  page: an account authorized only through this channel (no pool credential) did not show up at all and
  could not be switched to with "Set as client login"
- The account list now includes such accounts with a `Client only` tag: view details, query credits,
  switch the official client to them, and delete them (deleting also removes the wbcreds file; accounts
  present in both the pool and wbcreds still appear once, never duplicated)
- Client-only accounts (credentials live in `wbcreds`, not in the account-pool directory) have the same
  rights as regular accounts: included in gateway selection/forwarding, `/healthz` and gateway status
  stats, and the tray "account pool" count. Instant check-in, disable/enable, travel/keepalive/growth
  tasks, batch tasks, balance patrol and refresh, earned-credit details, official usage, daily reports
  and MCP quota summaries all include them; credentials are read from and refreshed back to their own
  `wbcreds` files, never written into or overwriting the account-pool directory
- A successful official-client QR authorization now broadcasts an account-change event so the list
  updates without restarting; on-screen notes were updated accordingly
- Fixed switching to a "client only" account being rejected as a cross-channel switch: the official
  auth file (`workbuddy.cn` domain) carries no realm field and used to be parsed as `cn`, which was then
  compared against the target's `workbuddy` realm. `workbuddy` and `cn` now count as the same domestic
  channel; only switching to `global` is rejected. After the precheck passes, the session picker opens
  as usual and the selected sessions are cloned/synced to the target account
- Credential-source tweak: when an official login snapshot exists it is now **always preferred** for
  switching (even if wbcreds is newer), so the client's startup refresh no longer rotates and invalidates
  the wbcreds refresh token; wbcreds stays a separate credential chain for account tasks/keepalive (which
  renews it automatically after one re-scan). If the snapshot fails verification, switching still falls
  back to wbcreds automatically
- Keepalive/task refresh detects a "consumed" wbcreds (snapshot newer than wbcreds) and skips refreshing
  with the rotated stale refresh token instead of hitting 12153 and falsely flagging "re-login required";
  the account stays online and the official client login / switching are unaffected
- 90-second post-switch watch: WorkBuddy performs a plaintext→ciphertext migration and its first token
  refresh asynchronously after launch; the switch can verify successfully yet the client logs itself out
  30–60 seconds later with "login expired". A background watcher now keeps an eye on the auth file:
  once it settles, the post-refresh official auth file is re-snapshotted; if the target account gets
  logged out, the previous login backup is restored automatically, the client restarted, and the target
  account flagged as "re-login required" with a prompt to scan again

- Auto-update downloads now fall back across multiple channels: when direct github.com times out or is
  reset, it retries via the GitHub API asset endpoint and the gh-proxy mirror; checksums.txt uses the same
  fallback chain, fixing "download failed: dial tcp ... timeout" on flaky networks
- Fixed Windows in-app update leaving the old version running / a stale `.old.exe` on the desktop: a
  detached helper now waits for the old process to exit, cleans up the old file and starts the new
  version (the old fixed 2-second delay could lose the race with the single-instance mutex)
### v1.0.22

**Fixes: switching robustness + selected sessions sync back into the original session**

- When the auth file is missing (the client signed itself out / deleted it), switching now prefers the
  official-client credential (wbcreds) to restore the login instead of writing a stale snapshot and
  triggering another 401 sign-out
- After stopping the client the auth file is checked again: if it already belongs to the target account,
  the switch is treated as same-account (no rewrite, no clone), covering the race where the precheck
  reads an empty UID while the client is rewriting the file
- New session-family map (`~/.buddybot/clientswitch/session_links.json`): when a selected session already
  has its original in the target account, its latest body and metadata are synced back into that original
  session (keeping its id and created time) instead of creating a duplicate copy; a new copy is created only
  when the target account has no such session. One session per account with two-way content sync
- Fixed session-DB snapshot filename collision when two clones happen within the same second

### v1.0.21

**Fix: "Use as client login" sometimes did nothing (client stayed open, or reopened on the old account)**

- Newer Windows builds (5.13+) actually run `versions\<ver>\WorkBuddy-app.exe` plus helper
  processes; `Program Files\WorkBuddy\WorkBuddy.exe` is only a launcher that exits right away
- The old code looked up the configured path's image name via `tasklist`, never saw the real
  process, and skipped "exit client"; the old stop command also matched only the launcher path
- The old client therefore kept the single-instance lock and stayed on the old account, the
  newly written credentials never took effect, and reopening brought the old session back
- The whole client process family is now matched by install root + product name: precheck
  detects a running client, stop terminates every related process and waits until they are
  really gone before writing credentials, and start launches `WorkBuddy-app.exe` from the
  versioned directory directly with `--remote-debugging-port=<port>`
- Auto-discovery now also covers the `Program Files\WorkBuddy` install layout
- **Auth storage path aligned with 5.13.1+**: WorkBuddy moved its auth file from
  `%LOCALAPPDATA%\CodeBuddyExtension\Data\Public\auth\` to `~\.workbuddy\auth\workbuddy-desktop.info`;
  the old code kept writing to the legacy path, which the client no longer reads. The new path is
  chosen from the official `.migrated` marker (older clients still fall back to the legacy path)
- Before switching away, the current account's raw official auth file is snapshotted per account;
  when switching back later and the pooled refresh token has been rotated away, the snapshot is
  written back directly instead of failing
- Switching to the account the official client is already logged in as no longer refreshes or
  rewrites the auth file; the client is simply restarted
- When the server rejects a refresh token, the account is immediately marked "Re-login required"
  and the list refreshes (previously the list kept showing Online until you tried to switch)
- **WorkBuddy 5.13+ login realm**: 5.13.1+ switched to the workbuddy.cn realm (older builds used
  codebuddy.cn) and tokens from the two realms are not interchangeable. Writing pooled legacy-realm
  credentials into the new auth file logs in briefly, then the client signs out after ~30 seconds and
  the shared refresh token is revoked (hence "switched, then kicked out, both sides need re-login")
- Switching is now **snapshot-first**: each account's latest official auth file is snapshotted
  automatically while it is logged in (refreshed on every precheck and switch-away); switching back
  restores that snapshot instead of overwriting it with pooled credentials. If the target has no
  snapshot and the login realms differ, the switch is refused with a clear hint instead of writing
  credentials that are guaranteed to be rejected
- Key switch steps are appended to `~/.buddybot/clientswitch/switch.log` (precheck, process stop,
  snapshot, cloned session counts) for easier diagnosis
- **New "official client" QR channel**: WorkBuddy 5.13+ signs in on the `www.workbuddy.cn` realm, so the
  pooled `codebuddy.cn` credentials cannot be used for the desktop client. Pick "Official client" under
  "Add account" and scan once with that account; a separate workbuddy.cn credential is stored in
  `~/.buddybot/wbcreds/<uid>.json` (never overwrites the pooled account)
- **Automatic fallback when a snapshot has expired**: the client rotates its refresh token while running,
  so an old snapshot is rejected (manually logging into another account in the client also revokes the old
  session). When restoring a snapshot fails, the switch now retries once with the official-client
  credential; every successful switch stores a fresh snapshot; when neither exists, the error tells you to
  scan that account under "Add account -> Official client"
- **Sync back into the original session**: when switching and a selected session already has a counterpart
  (same session family, recorded in `~/.buddybot/clientswitch/session_links.json`) in the target account, the
  latest body and metadata are synced into that original session (keeping its id and created time) instead of
  creating a second copy; a new copy is only created when the target account has no such session. Switching
  back and forth keeps one session per account with two-way content sync
- **Prefer wbcreds when the auth file is missing**: after the client signs itself out (401) the auth file is
  gone and the old snapshot has usually been rotated stale; switching to that account now uses the official-client
  credential (wbcreds) directly instead of writing the stale snapshot and triggering another 401 sign-out
- **Re-check the current account after stopping the client**: the precheck may read an empty UID while the
  client is deleting/rewriting the auth file, mistaking "switch to the current account" for an account change;
  the auth file is read once more after stopping, and if it already belongs to the target the switch is treated
  as same-account (no rewrite, no clone), avoiding a stale-snapshot 401 sign-out
- **Concurrency guard and faster switch**: switching is now mutex-protected (clicking again while a switch is
  running returns a clear "switch in progress" error instead of concurrently rewriting the auth file);
  stopping the client is unconditional with a short wait (no longer relying only on the precheck result, so a
  transient process-enumeration miss cannot let the client sign out in the middle of cloning); session cloning
  now happens before the auth file is rewritten (a clone failure no longer damages the auth file); a switch is
  declared successful as soon as the client rewrites the auth file (typically 10-15s instead of always waiting
  90s); clone stages are logged (clone-start/backup/list/copy/done)

### v1.0.20

**Account switch: the session picker now matches the WorkBuddy sidebar**

- The picker used to list every non-deleted row in the local session store for the account
  (measured: 470 rows for a single account) while the WorkBuddy sidebar showed only 15.
  The extra 455 were metadata-only shells — automation leftovers plus copies cloned by
  earlier account switches — and they cannot be opened in WorkBuddy at all
- The listing is now filtered to "has body + not archived + not deleted": **470 → 15**,
  matching the sidebar one by one
- Cloning skips sessions without a body file, so no more unopenable empty rows pile up
  in the target account (the source of the runaway growth)
- The session count in the pre-switch notice uses the same criteria (it previously
  ignored `deleted_at` entirely and reported numbers in the tens of thousands)

**UI: the tray icon is finally our own**

- The Windows system tray used Wails' default icon; it now uses the project's `appicon.png`
- The PNG is embedded directly (Wails' `CreateSmallHIconFromImage` supports PNG natively),
  so there is no separate `.ico` to keep in sync

### v1.0.19

**Account switch: copy only the sessions you pick**

- Switching no longer clones the whole session library: a picker lists the available
  sessions beforehand and only the checked ones are copied; checking none copies none
- Session-library snapshots are pruned: only the 3 most recent are kept
- New backend API `ClientSwitchAPI.SwitchWithSessions` plus the cloneable session list
  (`Precheck.sessions`)

**UI: a brand-new page header layer**

- Every page now uses one "description + actions" card instead of the old
  "description strip + floating right-aligned button row"
- White wide sidebar + current page title in the top bar; the console became a gradient
  hero card with colored stat cards and a trend chart

**Actual bugs fixed**

- The log page filter bar used `nowrap` + `overflow:hidden`, cropping options such as
  "credit detail", "last 1 hour" and "2xx success" — it now wraps, every option is visible
- The segmented control track was nearly the same color as the page background — it now
  has a border and the selected item uses a white background with primary-colored text
- The plugin center's rule text / command allowlist are now side by side
- The "Update now" button changed from a pale purple pulsing glow to a solid primary
  capsule with an up-arrow icon
- The command palette (Ctrl/⌘+K) gained the missing agent integration, free quota,
  plugin center, skills market and prompt library pages

---

## Features

**Account Pool**
- Account aggregation: scans local credential files to build the pool automatically; QR-code onboarding (CN / international) and credential import/export
- Status derivation: online / cooldown / expired / re-login needed / disabled — all computed from real expiry times
- Expiring-first: near-expiry credits and tokens are surfaced and prioritized

**Automated Tasks**
- Auto check-in: daily `/v2/billing/meter/daily-checkin` + streak reward tier redemption + using up lottery draws
- Token keep-alive: near-expiry credentials refreshed and written back automatically, along with real balance breakdown (used / total / expiring) and dynamic model catalog refresh
- Cat travel: fully automated adopt / dispatch / claim state machine (international accounts without this system are skipped honestly)
- Real scheduler: triggers at configured hours and writes task logs; policies adjustable in Settings

**OpenAI-Compatible Gateway**
- Unified endpoint `/v1/chat/completions`; SSE streamed as-is; non-streaming supports incremental tool_calls aggregation
- Pool resilience: automatic rotation on 429/5xx/401/network/balance failures; on 401 the token is refreshed before retry
- Session stickiness: same `session_id` pinned to one account, reusing upstream prompt cache to cut costs
- Quota & security: per-key token/credit throttling, model & IP allowlists, SHA-256 key auth
- deepseek-family requests get `thinking:{type:"enabled"}` + default reasoning effort injected automatically

**Extras**
- One-click agent integration: Claude Code / Codex / OpenCode / Pi / Kimi Code / CodeBuddy configs written automatically, with rollback
- Analytics: token usage, success rate, P50/P90 latency — aggregated from real logs only
- Chat Playground: built-in console exercising the full auth / quota / routing / metering pipeline
- Logs: unified search over request logs + task logs
- Data & backup: credentials, config, and keys stored locally with export support

## UI Tour

### Dashboard

Account pool and gateway overview: online accounts, request volume, token consumption, account credit balance, healthy-account ratio curve, pool status distribution (online / cooldown / disabled / expired), recent tasks and system health — auto-refreshed every 30 seconds.

![Dashboard](docs/screenshots/dashboard.png)

### Token Usage

Aggregated exclusively from real gateway-recorded usage: total tokens, daily average, request count, sessions, success rate, and average latency (P50/P90). Switch between 1/3/7/30-day ranges, split by input/output/cache, and compare against official usage.

![Token Usage](docs/screenshots/tokens.png)

### Account Management

The core of the account pool: scans local credential files to build the pool automatically. Supports QR-code onboarding (CN / international), credential import/export, batch check-in, batch disable; filter by status (online / cooldown / expired / re-login needed / disabled), sort by expiring credits first; per-account views for credit balance, token validity, recent activity, and manual refresh.

![Account Management](docs/screenshots/accounts.png)

### API Keys

Gateway access key management: create/revoke SHA-256 keys, per-key quota throttling (tokens / credits), model & IP allowlists, usage and last-used tracking.

![API Keys](docs/screenshots/keys.png)

### Chat Playground

A built-in OpenAI-compatible debugging console wired directly to the local gateway `/v1/chat/completions`: model picker (with context length and local usage hints), System Prompt, Temperature, max_tokens, streaming (SSE), session stickiness, reasoning effort, quick prompts — exercising the full auth / quota / account-routing / metering pipeline.

![Chat Playground](docs/screenshots/chat.png)

### Agent Integration

One-click gateway setup for popular coding agent clients — each client's config file is written automatically:

| Client | What gets written |
|---|---|
| Claude Code | env in `~/.claude/settings.json` (ANTHROPIC_BASE_URL / AUTH_TOKEN / model slots) |
| Codex | model_provider in `~/.codex/config.toml` and OPENAI_API_KEY in `auth.json` |
| OpenCode | provider.workbuddy added to `~/.config/opencode/opencode.json` |
| Pi | providers.workbuddy added to `~/.pi/agent/models.json` |
| Kimi Code | default_model and providers in `~/.kimi-code/config.toml` |
| CodeBuddy / WorkBuddy | vendor=WorkBuddy custom model entry in `models.json` (existing models untouched) |

Pick model slots, filter by model family, integrate or roll back with one click — client configs are backed up and restorable anytime.

![Agent Integration](docs/screenshots/agents.png)

### Skills Market

Browse and install skill packs to extend agent domain capabilities.

![Skills Market](docs/screenshots/skills.png)

### Prompt Library

A curated library of productivity prompts — copy any prompt to the clipboard in one click.

![Prompt Library](docs/screenshots/prompts.png)

### Logs

Unified viewer for gateway request logs and scheduled task logs: filter by level/time, inspect per-request account routing, model, token usage, and error details.

![Logs](docs/screenshots/logs.png)

### Settings

Grouped configuration: General (language/theme), Gateway (port/toggles), Security & Access (REST token), Prompts & Models, Session Stickiness, Scheduled Tasks, Account Pool Strategy, Data & Backup, etc. Everything persists to the local `config.json`.

![Settings](docs/screenshots/settings.png)

## Gateway

Once started, an **OpenAI-compatible** endpoint is served locally (default `:7863`):

```
POST http://127.0.0.1:7863/v1/chat/completions
Authorization: Bearer <key created in "API Keys">
```

- **Streaming / non-streaming**: SSE relayed as-is; non-streaming supports incremental tool_calls aggregation and reassembly
- **Pool resilience**: account-level failures (429/5xx/401/network/balance) trigger automatic rotation and retry; on 401 the refreshToken is exchanged for a new token (atomically written back) before retrying; requests with a `session_id` stick to the same account (better upstream prompt caching)
- **Quota & allowlist**: per-key token/credit quota throttling, model & IP allowlists
- **Reasoning models**: deepseek-family requests get `thinking:{type:"enabled"}` + default reasoning effort injected automatically
- **Cache optimization**: per-account isolated `prompt_cache_key` injection (stable within a session, reusing upstream prefix cache for significantly lower cost)

See [docs/OPENAI-GATEWAY-INTEGRATION.md](docs/OPENAI-GATEWAY-INTEGRATION.md) for client integration examples, or use the Agent Integration page to write configs automatically.

## Scheduled Tasks

A real scheduler triggers tasks at configured hours and writes task logs:

- **Daily check-in**: `/v2/billing/meter/daily-checkin` + streak reward tier redemption + using up lottery draws
- **Token keep-alive**: refresh near expiry and write back; also fetch real balance breakdown (used / total / expiring buckets) and refresh the upstream dynamic model catalog
- **Cat travel**: adopt / dispatch / claim state machine (international accounts without this system are skipped honestly)
- **International account check-in day**: claim a one-shot trial booster pack instead (idempotent 14051)

## Getting Started

```bash
# Install Wails CLI (one-time)
go install github.com/wailsapp/wails/v3/cmd/wails3@latest

# Development mode (hot reload)
wails3 dev

# Build
wails3 build -platform darwin/arm64    # macOS
wails3 build -platform windows/amd64   # Windows
```

Frontend-only preview (browser, UI only without real data):

```bash
cd frontend && npm install && npm run dev   # http://localhost:5173
```

The browser preview does not connect to the local backend — pages honestly show errors and empty states (no mock data is ever filled in).
Run via `wails3 dev` or an installed build for real data.

## Data Sources (Real-Implementation Boundary)

- **Accounts**: scans real credential files under `auth_dir` (both nested and flat layouts supported); status derived from real expiry times
- **Gateway**: SHA-256 key auth, model/IP allowlists, token/credit quota throttling, real metering per key and per account
- **Upstream calls**: real requests to `{realm-base}/v2/chat/completions` (official desktop client fingerprint headers + SSE relay,
  see `internal/core/upstream.go`); usage comes from upstream responses, and errors drive account cooldown by category
- **Statistics**: aggregated from real request/task logs only; metrics without a data source display as empty or "not integrated"
- **Model catalog**: three-way merge of local seed catalog + upstream dynamic catalog (refreshed on keepalive cycles,
  non-chat models excluded per nonChatModel rule) + locally observed models
- Every number on screen must be traceable to real data: **no mock fallback** — the browser environment shows explicit errors or empty states

## Project Layout

```
workbuddy-desktop/
├── main.go                 # Wails v3 entry (frameless window + service registration)
├── tray.go                 # System tray
├── internal/
│   ├── core/               # service / store / gateway / scheduler / accounts / stats / models
│   └── api/                # Service bindings (Accounts/Config/Gateway/Keys/Logs/System/Stats/Models/Chat/Agents)
├── docs/                   # Gateway integration docs + UI screenshots
└── frontend/
    ├── src/
    │   ├── styles/         # tokens.css (design system) + app.css (component styles)
    │   ├── components/     # layout (TitleBar/Sidebar) + common (feedback/state blocks)
    │   ├── pages/          # Dashboard / Tokens / Accounts / Keys / Chat / Agents / Skills / Prompts / Logs / Settings
    │   ├── services/       # api.ts (IPC bridge, zero mock) + events.ts (backend event subscriptions)
    │   ├── hooks/          # useAsync (real error exposure) / useTheme
    │   └── types/          # re-exported from generated Wails bindings (single source of truth)
    ├── bindings/           # wails3 generate bindings output (do not edit by hand)
    └── dist/               # Build output (embedded into the binary via go:embed)
```

## Development Conventions

- The frontend accesses the backend only through `services/api.ts`; types are re-exported from `wails3 generate bindings` output — hand-written mirror types are forbidden
- Colors/spacing/radii must use `tokens.css` variables; hardcoded color values are forbidden
- WAF fingerprint sanitization, reasoning-effort downgrade, and activity reporting (inflating conversation volume) are intentional omissions: the first two will be completed per reference implementations once real-account risk control is observed; activity reporting involves fabricating conversation volume and will not be implemented; orphan tool_call pairing cleanup and malformed-argument detection are defensive items to be added when real-account testing exposes issues
