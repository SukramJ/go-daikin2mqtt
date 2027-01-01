# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A pure-Go daemon that bridges the **Daikin ONECTA cloud API** to **MQTT** with optional
**Home Assistant** auto-discovery and a diagnostic web UI. It polls Daikin devices through
the cloud, publishes their state to MQTT, and applies HA commands back as ONECTA PATCHes.
An optional **local-first mode** instead reads/writes the indoor units over their local
**Faikin/Faikout** MQTT interface (see "Local-first & multi-split" below and `docs/design.md`).
Two binaries: `daikin2mqtt` (the daemon) and `daikin2mqtt-util` (auth/diagnostics CLI).

## Commands

```bash
make build            # both binaries → bin/  (ldflags inject version/commit/date)
make test             # full suite with -race
make check            # the local gate (no hook runs it): vet + fmt-check + lint + test
make lint             # golangci-lint (config in .golangci.yaml; version "2", many linters)
make fmt              # gofumpt + goimports, in place
make run              # build daemon + run against ./config.yaml
make setup            # install dev tooling AND wire git hooks (run once per clone)

# single test / package
go test -run TestEntityObjectID ./internal/hass/
go test ./internal/coordinator/

# util CLI — add --mock <example-id> to devices/points to hit the ONECTA mock endpoint
go run ./cmd/daikin2mqtt-util devices --mock altherma-air-to-water-wlan
```

Go ≥ 1.27, `CGO_ENABLED=0`. Few deps: `golang.org/x/sync`, `yaml.v3` and the owner's own modules
(go-bridgeui, go-ha-catalog, go-hamqtt, go-mqtt) — keep it that way.

## Heads and sources

- A file opens with the MIT head naming "The go-daikin2mqtt Authors" (`AUTHORS`); a file with a
  portion of another work names that work on the same line. Rules: `docs/provenance.md`.
- `go test ./script/headercheck` checks the heads, `THIRD-PARTY-NOTICES.md` and that comments carry
  no numbers of working papers; its lists are the `.tsv` files beside it.
- What a comment or page says about ONECTA, the Faikin firmware or Home Assistant names its source,
  or says that it is not verified. Comments are in own words; another project is described, not judged.

## Workflow gotchas

- **Direct commits to `main`/`master` are blocked** by `.githooks/pre-commit` (wired via
  `make setup`/`make hooks`). Always branch + open a PR. Override once with
  `ALLOW_MAIN_COMMIT=1 git commit …` only if truly needed. Merging/pulling into main is fine.
- **Release procedure** (used for the 0.1.x tags): bump the version in **five** places in one
  commit — `internal/version/version.go` (the `Version` default), `addon/config.yaml`,
  `addon/Dockerfile` (`BUILD_VERSION`), add a `# Version X.Y.Z (YYYY-MM-DD)` section at the
  top of `changelog.md`, **and** a matching (condensed) section at the top of
  `addon/CHANGELOG.md` — that file is what Home Assistant shows as the add-on changelog in
  its UI, so it must never be forgotten. Then branch → PR → squash-merge → tag **`vX.Y.Z`** (note the `v`
  prefix; `0.1.0` is the lone exception). `make release` reads the version from
  version.go's default; `release-on-tag.yml` cross-compiles and extracts release notes from
  changelog.md.

## Which model does which work

Set by the owner for the go-fabric family on 2026-10-10 (go-fabric's
`CLAUDE.md`); the review split of 2026-11-08 (go-fabric #456) likewise.
Adopted here on 2026-11-08; re-cut by the owner on 2026-11-15, mirrored
from go-fabric #529 and openccu-loom #1108 (in the owner's words: "Wichtig
ist, dass die Qualität hoch ist, aber Fable gezielt für die Dinge eingesetzt
wird, die es wirklich besser kann"). The bar is unchanged: a statement about
the ONECTA cloud API, Faikin or Home Assistant discovery that lands in this
repo is cited later as fact — a comment that names a caller or a consumer, a
docstring that states what the other side does, a `changelog.md` line — so
it comes from the strongest model. But the strongest model does only the
part that needs it: reading the reference and judging. The writing, the
mechanics and the code review are Opus. The agents in
[Sub-Agent Delegation](#sub-agent-delegation) carry a default model each;
the rows below decide when a call overrides it (`model:` on the Agent tool).
Implementation defaults to Opus.

| Work | Model |
| --- | --- |
| **Coordination** of a slice: starting agents, integrating, guards, pull requests, status | **Opus**, in a fresh session per slice (the state is in the notes and the memory, never in a long context) |
| **Planning and decisions:** the slice plan; the decision briefs for the owner, design reviews and audits; *which* guard gets built and its bite line; the verdict where the ONECTA documentation, a recorded response, Faikin, go-hamqtt and openccu-loom's ADRs contradict each other | **Fable**, as a targeted agent |
| **Reading the reference and judging:** what the ONECTA cloud API does (its documentation, a recorded response), what Faikin does, what Home Assistant discovery expects through go-hamqtt at its tag, what the topic layout (mqtt-smarthome 2.0, openccu-loom ADR 0083) requires, and what this repo's own code does (who calls, who consumes) — for `changelog.md` and every comment or docstring that names a consumer or an ONECTA API, Faikin or Home Assistant discovery behaviour; the adversarial read of the `hunt` agent | **Fable** gives the verdict with the lines as a short fact note; **Opus** writes the entry or the comment in the file's form; **Fable** reads the finished text once against its note. Every reference statement comes from Fable |
| **Implementation**, also on the security paths — OAuth2/PKCE and the token store (`internal/daikin/auth/`), the MQTT TLS and credential settings — and the other paths [Sub-Agent Delegation](#sub-agent-delegation) keeps out of an agent's hands (the MQTT topic layout, the discovery payloads); a characteristic in `characteristics.yaml`, a discovery field; tests; changelog and docs; rebases and merge conflicts | **Opus** (the `impl` default; also what fast mode runs on) — with the Fable read of the next row before it merges where it touches one of those paths or mirrors a reference |
| **Review** of a slice's pull request | **Opus** does the code review — correctness, concurrency, error paths, tests, the fixed report shape. **Fable** reads on top, bounded: behaviour against the ONECTA documentation, a recorded response, Faikin and go-hamqtt at its tag, the paths of the row above, and every finding of high or medium severity for confirmation before it reaches an implementer |
| **Citations** | **Opus** checks every range (the file, the lines, the construct the sentence names). **Fable** reads every citation that is the reason for behaviour ("as ONECTA returns", "as Faikin does", "as ADR 0083"), every doubtful one and a sample of the rest |
| Work a test or generator checks immediately: `make fmt`, a table case on an existing pattern; search and first reading of a tree whose result a stronger model or the owner reads again | **Sonnet** (the `guard` default; `impl` with `model: "sonnet"`) |
| Mechanical inventories whose answer is a list the caller can re-grep: which files reference X, which links are dead, which entries lack a counterpart | **Haiku** (`sweep` default) |

Sonnet never writes a claim about an ONECTA API, Faikin or Home Assistant
discovery behaviour into the repo. Opus does not either: it writes what
Fable's fact note states. Haiku returns lists, never verdicts. When in doubt
whether a statement is a reference fact, it is one.

---

## Sub-Agent Delegation

As go-fabric's and openccu-loom's rule (owner, 2026-10-10). The main
conversation coordinates: integration, guards, sub-agent steering, final
verification, and push / pull request / tag. Planning, contract and wire
decisions and guard specifications come from Fable (the planning row of
[Which model does which work](#which-model-does-which-work)) and reach the
coordinator as a plan or a fact note. It still does not own typing.

**Delegate what a gate can prove; keep what only a reader can accept.**
Delegate freely: table cases, fakes, scaffolding, fixture updates, doc and
link cleanups, version bumps across the changelog set, inventories and grep
sweeps. Never delegate to an agent: `internal/daikin/auth/`, the MQTT topic
layout (mqtt-smarthome 2.0, ADR 0083), the discovery payloads — those are
implemented in the coordinating session, and the stop conditions of
`.claude/agents/impl.md` keep them out; *which* guard gets built is Fable's.
Locating is delegable; reading is not.

| Agent | Default model | Use for |
|---|---|---|
| `impl` | Opus | scoped implementation with a stated acceptance command |
| `guard` | Sonnet | tests from a caller-written guard spec, plus the bite proof |
| `sweep` | Haiku | read-only inventories and grep sweeps, high fan-out |
| `hunt` | Fable | adversarial read-only defect hunt, ranked candidates |

Each default is one row of
[Which model does which work](#which-model-does-which-work); a call that
falls into another row passes `model:` on the Agent tool — `impl` with
`model: "sonnet"` for work a generator or formatter checks immediately.

**Size CPU-bound fan-out from the host, never from a constant** — the owner
works from a 4-core box and a 14-core box:

```sh
cores=$(nproc); agents=$(( (cores - 1) / share ))   # share = cores per agent
```

Check the 1-minute load first; if it is at or above the core count, run one
CPU-bound agent and queue the rest. Eight concurrent agents is a practical
ceiling whatever the core count. Every CPU-bound agent must **pin** its share
in the command it runs (`GOMAXPROCS=<share> go test -p <share> ./internal/x/...`, `golangci-lint run --concurrency=<share>`) — handing out a number without
pinning it changes nothing. Read-only agents cost no core worth counting;
6–8 is a practical ceiling there.

Two hard rules: **no sub-agent runs the full gate (`make check` (vet, fmt-check, lint, race tests)) or a
repo-wide lint** — the full gate runs once, in the main conversation, at the
end of the slice — and **no two writing agents in the same package**
(disjoint file sets, or `isolation: "worktree"`).

Every brief carries five things: the files and public surface plus one style
reference; the acceptance command the agent runs itself; the invariants it
touches; **stop conditions** (new dependency, API or wire change, credential
handling, an ADR-shaped decision — a stop is a successful outcome); and a
report format ≤ 250 words, large artefacts to the scratchpad as a path.

**A report is a claim.** Read the diff, run the gate yourself. For `guard`,
the acceptance artefact is not a green test but the **bite proof**: the named
production line removed, the test observed red with its message, the line
restored, green again.

---

## Token use

Set by the owner on 2026-10-14 ("Wichtig ist mir eine effiziente Nutzung
der Token"), as go-fabric's rule of the same date. A slice costs on
the order of half a million to a million tokens per implementing agent
before the owner's review; the rules below are what keeps that from
doubling.

- **Read slices, not files.** `sed -n a,bp`, `grep -n` with a tight
  pattern and `head`; a whole file only when the task is the file. Never
  re-read what is already in context; cite the earlier read.
- **Delegate first reads.** A source tree's inventory (go-hamqtt, go-mqtt, openccu-loom's ADRs, this repo)
  is a `sweep` or Sonnet read written to the scratchpad with `file:line`
  for every fact; the owner spot-checks the load-bearing lines and verifies
  every fact about the ONECTA cloud API, Faikin or Home Assistant discovery before it enters a brief,
  `changelog.md` or a comment that names a consumer — the agent's result is a map, never a citation.
- **Logs by their summary.** The gate (`make check` (vet, fmt-check, lint, race tests)) runs in the
  background with a summary file (one line per gate, `FAIL`/`ok` lines
  only); read the summary, and open a log only on failure, with `grep` for
  the failure markers and the error strings — never `cat`. The same for CI:
  the job log is fetched once to a file and grepped.
- **One turn, every independent call.** Reads, checks and background
  starts that do not depend on each other go out together; a wait is a
  `Monitor` or an `until` loop in the background, not polling by hand.
- **Short artefacts.** A brief names files, decisions and the acceptance
  command, not prose; a report follows the fixed shape of
  [Sub-Agent Delegation](#sub-agent-delegation) (≤ 250 words, large
  artefacts as a scratchpad path); status messages to the owner are short,
  outcome first, in German.
- **Skip what cannot have changed.** No regeneration for a comment change;
  no second gate run for a notes-only commit — say what was skipped and
  why.
- **Edit by script.** Several replacements in several files are one
  scripted call with asserted anchors, not a chain of interactive edits;
  a generated or formatted artefact is regenerated, never patched.
- **The strongest model for the part that needs it.** Set by the owner on
  2026-11-15. Fable reads references, judges and plans (the table above);
  it does not coordinate, format, write prose or run mechanics. A Fable
  agent's brief is bounded: the lines to read, the question to answer, a
  fact note back.
- **Few turns in a long session.** A coordinator waits for several agents
  at once and integrates them together; a status message carries new
  information or is not sent; a slice starts in a fresh session.
- **The assistant says when to clear the context.** Set by the owner on
  2026-11-15. It does not wait to be asked: it proposes a fresh session
  when a slice or a pull request is merged; when the context has been
  summarised once and the work that remains is of another kind; or when
  what it still needs fits in a short hand-over and the turns are mostly
  waiting for agents or pipelines. It does NOT propose one while agents of
  the session are running or a decision of the owner is open. The proposal
  comes with the hand-over already written — the state, the open points
  with where each goes, the next step, the lessons — into the memory file
  and the notes (never only into the chat), and with the exact way to go
  on: `/clear`, the model to switch to (`/model`), and the first message
  to send, which names the files to read.
- **The pipeline's guards before the pull request, not after.** The local
  guard set is `make check` (vet, fmt-check, lint, race tests),
  `make build` and `make version-check`, which cover the lint, test and
  build jobs of `.github/workflows/ci.yml`. A red pipeline costs a round of
  coordinator turns.
- **Agents read what the brief names.** An implementing agent gets the
  file list and the pinned sources in the brief, reads those, and reports
  in the fixed shape; it does not survey the tree. One agent per brief;
  two agents only on disjoint paths, at most one Opus agent at a time.
- **Push, pull request and tag are the session's own calls.** An
  implementing agent works locally — branch, commits, guards — and
  reports; the owner's session reads the diff, runs the gate, pushes,
  opens the pull request and tags the merge commit; the owner merges. A
  delegated push, pull request or tag is refused by the auto-mode
  classifier ("Create Public Surface", 2026-11-07), and the review in
  [Which model does which work](#which-model-does-which-work) sits
  between the agent's report and the push anyway.

---

## Architecture

### Runtime wiring (`cmd/daikin2mqtt/main.go`, `run()`)
Load config → load catalog → build `auth.TokenSource` → `client.Client` → build the MQTT client
(with LWT) → optional `hass.Discovery` → launch optional `web` server, the broker connects (main
and a separate Faikin one, both retried) and `coordinator.Run` side by side in an `errgroup`;
block until signal or first goroutine error. Everything that needs the broker hangs on
`PublishOnline`/`FaikinOnline`. An unusable `schedules.json` costs the scheduler only.

### Coordinator — the orchestration core (`internal/coordinator/`)
`Run()` spawns a **poll loop** and a **write drain**, coordinated by errgroup.

- **Poll cycle** (`pollOnce`): `cloud.GetDevices()` → `model.ParseDevices()` →
  `updateModeCache()` (records each MP's current `operationMode`, needed for mode-scoped
  setpoint PATCH paths) → `process.ResolveAt()` (flatten to `Point`s) → publish discovery
  *only when a rendered document changes* → publish each point's state → publish the
  **synthetic** climate topics (`hvac_mode`, `fan_mode`, `swing_mode`, `swing_h_mode`,
  `preset_mode`) that the combined HA climate entity consumes but that are not in the catalog.
- **Outages** (`outage.go`): a failed poll is repeated after 15 s, doubling up to the interval
  (`pollLoop`; such repeats do not count towards `connected` 1); a connection that comes up gets the
  documents of the last answer without a cloud request; `noteDevices` sends `online` false for a
  device missing from two answers in a row, also one an earlier run knew (`internal/devstore`, file
  `devices.json` in `diag.DataDir`), and only after that publish forgets it; `withKept` keeps an
  entity in its document when an answer lacks its value or only another operation mode has it, if
  the broker's document has it; commands older than two minutes are dropped.
- **Adaptive interval**: `cfg.PollInterval(hour)` returns a day vs. night value.
- **Manual refresh** (`refresh.go`): an HA **button** entity on the outdoor unit (topic
  `refresh`, `scope: outdoor` → one per outdoor unit) whose `/set` press makes the poll loop
  run a cycle **now** instead of waiting out the interval. It is a daemon action, not device
  data: the catalog entry matches the synthetic characteristic `daemonRefresh` (never reported
  by the cloud), so its point is synthesized in `refreshPoints` for discovery only and
  publishes no state (HA's MQTT button has none). Presses within `refreshMinInterval` (30s) of
  the last poll are dropped and concurrent presses coalesce; the reserve below keeps an
  automation from spending the ONECTA daily request quota.
- **Write path**: subscribes `<name>/set/+/+/+` at QoS 1 through go-hamqtt's
  `CommandRouter.HandleSet` (mqtt-smarthome §5.3: `{"val":x}` unwrapped, empty and retained
  payloads dropped), queues onto a channel, drains sequentially. Synthetic topics route to
  climate handlers; catalog topics resolve via `catalog.ByTopic`, coerce the value
  (`coerceWriteValue`: booleans in every §5.3 spelling → `on`/`off`, select token
  case-insensitive or a label → raw code, numbers rounded/clamped to the live range),
  substitute `{mode}` in the PATCH path from `modeCache`, then `cloud.Patch(...)`. Every
  rejected or failed set is logged at warn with topic and payload (`rejectWrite`). The
  climate fan/swing/preset label → token reversal lives in `climate.go` (`canonicalAux`).

### Cloud client — one place for what the cloud needs (`internal/daikin/client/client.go`)
1. **Single global `cloudLock` mutex** — every GET and PATCH serializes through it, one request
   at a time (whether ONECTA would accept more is not verified).
2. **Scan-ignore window** — after a PATCH a GET may still return the old values, so for `SCAN_IGNORE` seconds
   `GetDevices` returns `ErrScanIgnore` during that window and the poll is skipped.
3. **Rate-limit accounting** — parses `X-RateLimit-*` headers; HTTP 429 → `ErrRateLimited`
   and is **not** a circuit-breaker fault.
4. **Day budget** (`budget.go`) — at a fifth of the day's requests, as the headers name them (no
   header, no reserve), no GET and no write marked `client.Automatic` (econo suspend/restore) is
   sent (`ErrBudgetReserve`); commands and schedules still are. One GET per `probeEvery` finds out
   when the count starts again. A PATCH for a device or management point the last successful GET did
   not return is refused (`ErrUnknownPoint`). `LastDevices` is that GET's answer, which the tools
   page shows instead of asking the cloud; until there is one, the page asks itself, at most once
   per 30 s (`deviceTree`).
5. **Retry + circuit breaker** — GETs retry 3× with exponential backoff + jitter on net/5xx;
   a breaker opens after repeated network errors and 5xx, on GETs and PATCHes.
   401/429/auth errors and a caller whose context ended never trip the breaker. A 401 triggers one token refresh + retry.

### Auth (`internal/daikin/auth/`)
OAuth2 Authorization-Code + **PKCE**. `callback.go` runs a temporary HTTP server for the
redirect (or the web UI's server hosts `/callback`). `tokensource.go` caches/persists the
token via `store.go` (JSON file, `0600`), refreshes ~60s before expiry, **re-persists rotated
refresh tokens** (a refresh that was sent is finished and stored even when its caller's context
has ended; `Settle` waits for it, as long as the nine seconds of a stop allow, before the process exits; one that cannot be stored is tried again at the next request for the token, a minute later at the earliest, `SaveError`; a login written by `daikin2mqtt-util auth` is taken over at the next refresh), and returns `ErrReauthRequired` when the refresh token is dead (daemon stays
up; user re-auths via UI or `daikin2mqtt-util auth`). `client_id`/`client_secret` come from
config/env, never the token store.

### Catalog-driven mapping (`characteristics.yaml` + `internal/catalog/`)
Coverage is **curated and deterministic**: only characteristics with an explicit `match` entry
are published. An `Entry` maps one ONECTA characteristic → MQTT/HA (`topic`, `name`/`name_de`,
`platform`, `device_class`, `unit`, `settable`, enum `values` with `label`/`label_de`,
optional nested `value_path`/`path` with a `{mode}` token, `precision`, energy `kind`, and
`scope` (`outdoor` = one entity per outdoor unit with write fan-out; see below)). Lookups:
`ByTopic` (write path), `Match(mpType, char)` (read path). `daikin2mqtt-util catalog-check`
reports live characteristics missing from the catalog.

### Process — JSON → Points (`internal/process/process.go`)
`ResolveAt` walks device → management point → catalog entry and extracts a scalar `Point`.
Three shapes: plain scalar; **nested** scalar via `value_path` (descends ONECTA "wrapper"
objects `{value, unit, minValue, maxValue, stepValue, settable}`, substituting `{mode}` with
the live `operationMode`); and **energy** (sums `consumptionData[...]` arrays into
daily/weekly/monthly totals). Live min/max/step from the wrapper feed HA `number` entities.

### HA discovery (`internal/hass/`, `internal/coordinator/bundle.go`)
One retained document per HA device at `<baseTopic>/device/<node id>/config`, rendered through
go-hamqtt (`RenderBundles`, `RenderScheduleBundles`). Devices are grouped; gateway
and outdoor units become sub-devices (`via_device`). The combined **climate** entity replaces
the individual power/mode/setpoint controls. Each entity also advertises a `json_attributes_topic`;
the coordinator publishes `{"data_source":"cloud"|"local"}` there (`publishDataSources`/`dataSource`)
so HA shows whether a value came from the ONECTA cloud or the local Faikin path. Static device
identity (model, serial, sw/firmware version, MAC) lives in the HA `device` object (from
`deviceInfos`), **not** as separate sensors. **Cleanup:** an entity that
leaves a document is marked removed in it (`ApplyTombstones`), and `sweepOrphans` clears this
daemon's own retained per-entity configs of 0.11 and earlier (`IsOwnConfig`: `daikin_…` uid + every
topic under our root and a polled device) that no document supersedes. Other integrations' configs
are never touched. `Discovery.Publish` renders the per-entity form for the goldens only.

**Entity-ID invariant (do not break):** `unique_id` and `default_entity_id` are English and
language-independent. `default_entity_id` is built by `entityObjectID(deviceName, topic)` =
`<domain>.<slug(deviceName)>_<english_topic>` (umlauts transliterated ä→a/ö→o/ü→u/ß→ss,
adjacent duplicate tokens collapsed) — HA otherwise derives the entity_id from the *localized*
display name, producing German IDs. Only the HA display `name` is localized. HA does **not**
rename already-registered entities, so an entity-ID scheme change requires deleting/recreating
(or renaming via the registry API) the existing entities.

### Local-first & multi-split (`internal/faikin/`, `internal/coordinator/{backend,local,outdoor}.go`)
Opt-in via `LOCAL_MODE` + `LOCAL_DEVICE_MAP` (ONECTA device ID → Faikin host; accepts a YAML map
or an `id=host,…` string). Three concerns, all sitting on top of the existing cloud path:

- **Control backend seam** (`backend.go`, `setCharacteristic`): every write routes to the local
  Faikin per-setting command topic (`command/<host>/<suffix>`, payload `true`/`false` for switches,
  built by `faikinCommand`) when the device is mapped AND the characteristic is locally
  controllable; otherwise the cloud PATCH. Anything Faikin does not model falls back to the cloud.
  (The combined `command/control` JSON does not take effect for outdoor silent on multi-split units.)
- **Local reads** (`local.go`): subscribe `state/<host>` per mapped device (the firmware's
  canonical state topic — the one its own HA discovery reads from; app form: `mode` word,
  `temp`=room, `target`=setpoint), translate and
  republish onto the **same** per-unit state topics (so HA sees identical entities); the cloud
  poll skips those topics (`localTopics`). In local mode each mapped device's HA `configuration_url`
  is pointed at its Faikin web UI (`http://<ipv4>/`, from the module's reported `ipv4`/`ipv6`),
  mirroring Faikin's own discovery (`applyFaikinConfigURLs`). Faikin may interleave **OS/heartbeat docs** (no AC fields)
  on `state/<host>` — `faikin.ParseState` sets `HasAC` (presence of `power`) and the read path
  **skips** them, else every entity would reset to its zero value. For settings the cloud does not
  expose for a unit (econo/streamer/outdoor silent/demand on the FTXA range, plus local-only
  telemetry), `localOnlyPoints` **synthesizes discovery points** so the entities still appear (state
  fed from Faikin). These catalog entries match a synthetic characteristic (`faikinLocal`) the cloud
  never reports, so they are only ever published via the local path. The same mechanism carries the
  per-unit **`faikin_restart` button**: not an AC setting but the firmware's own restart command
  (`command/<host>/restart`, revk `revk_command("restart")`, payload ignored) — `handleWrite` branches
  on the topic before the catalog lookup (`handleFaikinRestart`), forwards the `PRESS` payload to the
  module and never touches the cloud; unmapped devices are rejected. Telemetry placement follows the
  physics (verified on a live multi-split): power and lifetime energy are each indoor unit's **own**
  reading → published **per indoor unit** (`energy_total`, `power_consumption`; energy **held** per
  unit in `lastEnergy` so an idle unit reading 0 doesn't reset its `total_increasing` counter) **and**
  as a **system SUM per outdoor unit** (`outdoor_power`, `outdoor_energy_total`, … — `scope: outdoor`;
  energy sum never republished as 0). The fan and the liquid-line temperature are each unit's own too:
  `fan_speed` per indoor unit in rpm (= Faikin `fanfreq` Hz × 60; the S21 `RL` report is the
  responding unit's own fan) and `refrigerant_temperature` per indoor unit (its own coil reading) —
  0.8.2 fixed the earlier outdoor-shared misclassification of both. Values that are identical on
  every indoor unit are shared outdoor-unit readings shown **once** per outdoor unit
  (`scope: outdoor`, aggregated **max**): compressor frequency, outdoor temperature. **Faikin dependency:** the firmware's
  `ha.enable` gates *both* its own HA discovery *and* the AC fields in `state/<host>`
  (`revk_state_extra` returns early when off), so local reads require `ha.enable = true`; duplicate
  Faikin entities are avoided by redirecting its `topic.ha` prefix, not by disabling HA — see
  `docs/faikin-home-assistant.md`.
- **Multi-split / dependency engine** (`outdoor.go`): outdoor groups keyed by outdoor serial
  (`groupMembers`). `scope: outdoor` catalog entries (`outdoor_silent`, `econo_mode`,
  `demand_control`) dedup to **one entity per outdoor unit** (in `hass.entityIdentity`) and
  **fan out** writes to all members. Mode sync resolves heat/cool conflicts across the group (a
  standard multi-split can't cool+heat at once), **last write wins** — but only members *known to
  be running* in the opposite compressor direction (`heating` vs `cooling`/`dry`) are switched;
  off/unknown units are **never** written to (the Faikin `mode` command force-powers a unit on, so
  a blind sync would switch on the whole house). Power/mode come from `powerCache`/`modeCache`,
  fed by cloud poll + Faikin state + successful writes (`noteWrite`); for locally-mapped devices
  the lagging cloud poll only bootstraps missing entries. powerful ⇄ econo are mutually exclusive. econo is
  `scope: outdoor` (it limits the shared compressor) but powerful stays per indoor unit: turning
  econo on clears powerful group-wide, and a powerful on **any** member suspends econo group-wide
  and restores it when the boost ends — manually or after the 20-min hardware timeout (the hardware
  does not restore it). This save/restore is an edge-driven, group-keyed state machine
  (`reconcileEconoSuspend` + `Coordinator.econoSuspend`) fed from both the local read path
  (`publishLocalState`) and the cloud poll (`reconcileEconoSuspendCloud`, skips locally-active
  groups). **Eco readback latch:** only a *running* unit reports econo on the serial bus — a
  standby unit executes the command but its status keeps reading econo off (Faikin gives up with
  `failed-set`), so `localOutdoorAgg` takes econo from the running members when any member runs
  (refreshing `Coordinator.econoLatch`) and from the latch (also fed by econo writes via
  `noteWrite`) when the whole group is off; otherwise the HA switch snapped back to off after the
  2-min outdoor hold. On by default; gated by `MULTISPLIT_MODE_SYNC` /
  `MULTISPLIT_OUTDOOR_AGGREGATE` / `ENFORCE_MUTUAL_EXCLUSIVE`.

The Faikin broker defaults to the main MQTT broker (connection reused); a distinct
`LOCAL_FAIKIN_SERVER` opens a second connection. That second connection is always plain
`tcp://` — `MQTT_TLS` covers the main broker only. With `MQTT_TLS` on and both
`LOCAL_FAIKIN_SERVER`/`LOCAL_FAIKIN_PORT` unset, the Faikin port defaults to `MQTT_PORT`
(not 1883), so the TLS connection is shared instead of a plaintext one opened to the same host. The dependency engine runs **above** the backend
seam, so fan-out works through either cloud or local.

### Weekly schedules (`internal/schedule/`, `internal/coordinator/schedule.go`)
Opt-in via `SCHEDULE_ENABLE`. A seven-day programme persisted to `schedules.json`
(atomic, `0600`, same pattern as `auth.Store`), edited in the web UI's calendar and
switchable from HA. Full rationale in `docs/schedule-design.md`.

- **The week is a ring of 336 half-hour slots** (`ring.go`). A block whose `end` is not
  after its `start` wraps modulo `SlotsPerWeek`, which covers both midnight and the
  Sunday→Monday seam with no special case. Per slot the highest `priority` wins; at
  equal priority the block that started more recently. `Segments` collapses equal
  neighbours into the effective blocks the calendar draws.
- **Writes happen at switch points only** (`engine.go`). A single `time.Timer` is armed
  on the next switch point computed as *wall-clock* time (`SlotStart`, in the configured
  zone), so DST shifts the schedule with the clock; a slot in the skipped or the repeated
  hour begins exactly once. Two mechanisms keep "manual wins
  until the next block": an idempotence cache per device (an action equal to the last
  applied one is not rewritten) and the
  **catch-up window** (`SCHEDULE_CATCHUP`, default 30 min): apply only when the block
  took effect (its start, or the end of a block that covered it: `Week.RunStart`) at most that long ago. On a timer tick the age is ~0; a daemon restarted deep
  inside a block records the state without writing. A block with `on_end: off` that a gap follows is switched off
  under the same rule, but never for an end that had passed when the document changed (`install`). A **gap clears** the cache, because
  after "no intervention" the same target state is a fresh instruction again.
- **No second write path.** `Coordinator.ApplySchedule` produces the same `writeReq`
  values an inbound `/set` produces and feeds the same channel, so multi-split mode sync,
  the local/cloud backend seam and the cloud lock all apply. **Order is load-bearing:**
  `hvac_mode` before `temperature_setpoint`, because the setpoint path contains `{mode}`
  resolved from `modeCache`, which `noteWrite` fills. All three scheduled characteristics
  are modelled by `faikinCommand`, so a mapped device is driven entirely locally (no
  ONECTA quota, no `scan_ignore` window). A device the poll has not resolved yields
  `ErrDeviceUnknown` ("not yet"); each completed poll calls `engine.Wake()`.
- **Two schedule types.** `Schedule.Type` is `indoor` (default, and what a 0.9.x file
  omits) or `outdoor`. An outdoor schedule targets an outdoor unit by serial and its
  blocks set `outdoor_silent` / `econo` / `demand` (each optional: unset = leave alone);
  validation rejects the fields and targets of the other type. `Target.Key()` maps both
  onto one opaque string (`outdoor:<serial>`), which is why the ring, priorities,
  catch-up and idempotence are literally the same code for both. Outdoor writes go to
  **one** group member — the `scope: outdoor` topics already fan out in `handleWrite`,
  so looping here would write everything twice.
- **HA:** one switch per schedule on the daemon's own device (`daikin_scheduler`), plus
  the per-device sensors `schedule_state` / `schedule_next_change` (synthetic catalog
  entries like the refresh button). The switch item
  `<name>/set/scheduler/<id>/enabled` fits the one `<name>/set/+/+/+` filter, so
  `handleWrite` just branches on the reserved item `scheduler` — no second
  subscription. A schedule deleted while the daemon runs is marked removed in the scheduler's
  document.
- **Slugs are frozen.** A schedule's id is derived from its name once at creation (same
  transliteration as `hass.slugify`: `ä→a`, not `ae`) and never changes again — renaming
  edits only `name`, so `switch.daikin_schedule_<slug>` survives it. `main` imports
  `_ "time/tzdata"`: the distroless image has no system zone database.

### i18n rules (`internal/catalog/localize.go`, `internal/web/i18n/`, `internal/web/assets/tools-i18n/`)
`LANGUAGE` is `en` (default/fallback) or `de`. **Localized:** catalog/entity display names,
enum labels, web-UI text. **Not localized:** MQTT topics, entity_ids, characteristic keys, and
command *values*. Schedules add a third category: a schedule's `name` and a block's `label` are **user
data** — no `name_de`, published verbatim in every language. The only daemon-produced
string in that path is the idle state of `schedule_state`, which is a catalog enum value
and therefore localized like every other label. The scheduler UI takes mode names from
the existing `operation_mode` catalog entry (served via `/api/schedules`) and weekday /
time formatting from `Intl`, so no second translation table exists; API errors carry a
stable `code` the SPA resolves as `sched.err.<code>`. The week starts on Monday in both
languages (the stored day keys are Monday-based). `TestI18nBundlesCoverEveryKey` enforces
that both bundles carry the same keys and that every key referenced from the HTML or JS
exists (tools page); `TestDashboardBundlesMatch` does the same for the dashboard's labels.

**Tokens on the wire, labels in discovery** (since 0.14, openccu-loom ADR 0083): every
enum status item — selects, `schedule_state`'s `idle`, the climate fan/swing/preset — carries
the API token; the discovery payload lists the localized labels and maps token ↔ label in its
value/command templates (`go-hamqtt` does it for selects under `StatusObjectEncoding`; the
climate builder and the schedule sensor state theirs). The set path still accepts a label
(`CodeForLabel` / `canonicalAux`).

### MQTT (`sukramj.dev/go-mqtt`, `sukramj.dev/go-mqtt/protocol`)
The owner's pure-Go MQTT client (5.0 by default, 3.1.1 supported), extracted into the shared
`go-mqtt` module (formerly a locally duplicated `internal/mqtt`): packet codec in `protocol/`,
TCP adapter, and a `Lifecycle` wrapper that auto-reconnects with backoff and re-fires
`OnConnect` (used to re-announce `connected`, `info` and the cached status). Narrow
`Publisher`/`Subscriber`/`Client` interfaces make the coordinator and discovery testable with
stubs.

### Topic layout (mqtt-smarthome 2.0, openccu-loom ADR 0083, since 0.14)
```
<name>/status/<deviceID>/<embeddedID>/<topic>             # retained {"val","ts","lc"}, QoS 0
<name>/status/<deviceID>/<embeddedID>/<topic>/attributes  # data_source document in val
<name>/set/<deviceID>/<embeddedID>/<topic>                # subscribed QoS 1 (refresh: action item)
<name>/status/<deviceID>/online                           # device reachability (bool)
<name>/{status,set}/scheduler/<scheduleID>/enabled        # per-schedule enable switch
<name>/connected                                          # 0 will/stop, 1 upstream down, 2 operational
<name>/info, <name>/maintenance/{set/loglevel,set/restart,stats}
homeassistant/device/<node id>/config                     # HA device documents, retained
```
`<name>` is `MQTT_TOPIC` (default `daikin`). All of it is composed in `internal/layout`
(`layout.Root`); `layout.Legacy` is the 0.13 tree, read only by the start-up sweep
(`coordinator/legacy_sweep.go`, exact owned shapes only) and by the frozen per-entity
discovery builders the retraction goldens are pinned against. `connected` is driven by
`coordinator/upstream.go` (cloud: last poll; local mode: Faikin link + known topology).
Maintenance (`MQTT_MAINTENANCE`, `MQTT_STATS_INTERVAL`) is go-hamqtt's `publisher.Instance`,
wired in `main` with the daemon's `slog.LevelVar` and its signal-context cancel; restart is
refused unless `publisher.DetectSupervised("DAIKIN_SUPERVISED")`. The HA identities
(`unique_id`, node ids, device identifiers) must not move — `TestHAIdentityUnchangedByTheTopicMigration`
pins them against v0.13.0.

### Web UI (`internal/web/`, `internal/state/`)
Optional (`WEB_ENABLE`, default off, bind `127.0.0.1:8080`, optional basic auth). Two pages
behind one server and one auth:
- **The dashboard (`/`) is go-bridgeui**, the one every go-*2mqtt bridge embeds.
  `adapter.go` maps `internal/state` onto its contract: every ONECTA device a device, every
  published point an entry (grouped climate / hot water / energy / schedule / local /
  diagnostics), every settable number/select/switch/button an item. The store is fed by the
  coordinator — `recordPoints` describes the points of each poll, `publishState` hands it
  every published status item (cloud, Faikin and scheduler alike) — so the dashboard shows
  what MQTT carries and costs no cloud request. A write goes through
  `Coordinator.Submit`, i.e. the same queue, validation and PATCH path as an MQTT `set`.
- **The tools page (`tools.html`)**, a vanilla embedded page (`//go:embed`, no build step),
  registered through go-bridgeui's `Options.Routes` and linked from the dashboard's
  navigation: OAuth login, device tree of the last poll, weekly-schedule editor, manual PATCH
  test, rate limit. Its config route is `/api/tools/config` (`/api/config` is the
  dashboard's). The routes that wait on the cloud extend their write deadline (`slow`).

The same server hosts the OAuth `/callback` (it returns to `tools.html`), so no inbound
port forwarding is needed. Linking the account (`access.go`: login and callback) needs the password,
Ingress or this computer as `localhost`. **HA-ingress aware** (relative asset URLs; can derive the
OAuth redirect URI from the request behind ingress).

## Config

Flat YAML (`config-template.yaml` documents every key). Every key is overridable by a
`DAIKIN_<KEY>` env var (a text key as it is, else bool/int/float coerced). Loader pipeline: file → env
override → defaults → validate. Required: `DAIKIN_CLIENT_ID`/`SECRET`, `MQTT_SERVER`. With
credentials missing the daemon starts **idle** (web UI reachable for setup) rather than crashing.
Local-first / multi-split keys (`LOCAL_MODE`, `LOCAL_FAIKIN_*`, `LOCAL_DEVICE_MAP`,
`MULTISPLIT_*`, `ENFORCE_MUTUAL_EXCLUSIVE`) and the scheduler keys (`SCHEDULE_ENABLE`,
`SCHEDULE_STORE_PATH`, `SCHEDULE_TIMEZONE`, `SCHEDULE_CATCHUP`) are validated only when
their feature switch is on; the
add-on surfaces them as options and `script/run.sh` maps them to env (`local_device_map` as a
list joined into the `id=host,…` scalar form). `MQTT_MAINTENANCE` (default true) and
`MQTT_STATS_INTERVAL` (seconds, default 60, 0 = off) are `*bool`/`*int` so an unset key keeps
its default; `MQTT_TLS`/`MQTT_TLS_CA`/`MQTT_TLS_INSECURE` select TLS to the main broker (port
default 8883 when TLS is on and `MQTT_PORT` unset; CA + insecure is refused; the tls.Config is
built at startup in `mainBrokerConfig`); `MQTT_TOPIC` is refused when it holds a wildcard, NUL or a leading `$`.

## Testing conventions

Table-driven tests with stub `CloudClient`/`MQTT`/`TokenSource` (narrow interfaces) and an
injectable clock for rate-limit/scan-ignore logic. Golden-style assertions against JSON
fixtures under `internal/process/testdata` and `internal/daikin/model/testdata`. Run with
`-race` (what `make test` does).
