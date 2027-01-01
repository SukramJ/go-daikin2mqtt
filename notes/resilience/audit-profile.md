# Resilience profile

What a resilience audit of this bridge starts from. It is the input of the
owner's `resilience-audit` method, which several repositories share and which
is kept outside this one. The page describes structure, promises and
decisions. It never names an open finding.

go-daikin2mqtt is one process between the Daikin ONECTA cloud, or Faikin
modules in the house (local mode), and one MQTT broker. It runs as a Home
Assistant add-on, a systemd service or a container. The profiles of go-mqtt,
go-hamqtt and go-bridgeui (`notes/resilience/audit-profile.md` in each) cover
what the libraries keep and promise; this page does not repeat it. "Not
stated" means that neither the documentation nor the code answers the
question. Read at v0.24.0 plus the step to go-bridgeui v0.12.0.

## What a user would lose

Home Assistant shows the units as unavailable and weekly schedules do not
switch; the units go on as they were last set. Without the token file the user
has to connect the Daikin account again. Without the schedule file all weekly
programmes are gone.

## State

`<data>` is `/data` in the add-on, `/var/lib/go-daikin2mqtt/daikin2mqtt` for
the service and `/config/daikin2mqtt` in the container.

| State | Where it is kept | Written when | Can it be recreated | Version mark | Code |
| --- | --- | --- | --- | --- | --- |
| Configuration | add-on: `/data/options.json`, written by the Supervisor; service: `/etc/go-daikin2mqtt/config.yaml`; container: `<data>/config.yaml` or environment | by the user or the first run of the installer, never by the bridge | by the user | none | `internal/config/load.go`, `script/install.sh`, `script/run.sh` |
| OAuth token | `<data>/token-store.json` or `TOKEN_STORE_PATH`, `0600` | at a login and at every refresh, which may bring a new refresh token, and while that fails again at the next request for the token, a minute later at the earliest; temporary file, sync, rename, directory sync; also by `daikin2mqtt-util auth` | only by a new login | none | `internal/daikin/auth/store.go`, `tokensource.go` |
| Devices of the account | `devices.json` in the data directory: `DAIKIN_DATA_DIR` (add-on and container: `/data`), else the state directory as for the reports, else memory | when a poll changes it; temporary file, sync, rename, directory sync | yes, by the next poll; a device that left before that stays `online` | `version` 1 | `internal/devstore` |
| Weekly schedules | `<data>/schedules.json` or `SCHEDULE_STORE_PATH`, `0600` | at a change in the web page or by the Home Assistant switch; temporary file, sync, rename, directory sync | no | `version` 1, `revision` counts changes | `internal/schedule/store.go`, `engine.go` |
| Diagnostic reports | `diagreports` in `DAIKIN_DATA_DIR` (add-on: `/data`), else `$XDG_STATE_HOME/daikin2mqtt`, else `~/.local/state/daikin2mqtt`, else memory | when a report is kept | no | `diagreport/v1` | `diag.Dir` |
| Catalogue `characteristics.yaml` | beside the program, or `--catalog` | delivered with each release | yes, from the release | none | `internal/catalog` |
| Last applied schedule action, eco to restore after powerful, highest energy counters, day's request budget, waiting writes | memory | while running | partly, from the next poll; the eco to restore is not | none | `internal/schedule/engine.go`, `internal/coordinator`, `internal/daikin/client` |
| Discovery documents, status items, `connected`, `info`, `maintenance/stats`, `maintenance/report` | broker, retained | on a change and after every connect | yes, from cloud or Faikin | `unique_id` with the prefix `daikin_` | `internal/hass`, `internal/layout`, `PublishOnline` |

## Supported upgrades

| From | To | Way back | Where it is promised |
| --- | --- | --- | --- |
| 0.11.x and older | 0.12.0: one document per device replaces the entity messages, which the bridge clears | clear each device document by hand, then start the older release | `README.md`, "Rolling back"; `addon/DOCS.md` |
| 0.13 | 0.14.0: new topics, ids unchanged; each start clears the 0.13 topics of its own devices after the first poll | start the older release; the 0.14 topics stay until cleared by hand | `README.md`, "Upgrading to 0.14" |
| before 0.17.0 | new `MQTT_TLS*` options; without a Faikin broker of its own the port follows the main broker | not stated | `changelog.md` |
| before 0.20.0 on 32-bit ARM | no add-on image | not stated | `changelog.md` |
| before 0.22.0 | schedules go to the room heating instead of the tank; old topics on the tank are cleared after the first poll | not stated | `changelog.md` |
| service before 0.22.0 or 0.23.0 | run the installer again: state directory, restart command; token and schedules are copied from the old home directory | not stated | `changelog.md`; `keep_state` in `script/install.sh` |
| before 0.23.0 | new access rules of the web page; values from the environment stay as typed | not stated | `changelog.md` |
| before 0.24.0 | connecting the account needs a login, Ingress or localhost; a fifth of the day's requests is kept for commands | not stated | `changelog.md` |

The oldest version an upgrade starts from is not stated. A schedule file with
another `version` is refused.

## Decided by the owner

Decided on 2027-01-01. Where a table on this page says "not stated" on one of these
points, the documentation does not state it yet and this decision counts.

- **Upgrade:** from every release. Versions may be skipped. A step by hand is allowed
  where the documentation names it, for example a renamed option.
- **Way back:** only with a copy made before the update. An older release must not
  silently damage newer data. Ways back that are already documented stay valid.
- **Power cut, full disk, missing peer:** what was confirmed stays, files stay
  readable, and the service goes on without a person or a restart. If the broker
  or the device is missing at start, the bridge waits for it.

## Dependencies

| Needs | If it is gone at start | If it goes while running | Code |
| --- | --- | --- | --- |
| Valid configuration, catalogue, CA file | the process ends with exit 1; without client id and secret it runs idle | read at start only | `run` in `cmd/daikin2mqtt/main.go` |
| MQTT broker, and a separate Faikin broker | each is tried again after 1 s at first, at most every 30 s later; the web page and the polls run meanwhile | go-mqtt reconnects; on the main broker all cached status items, `connected`, `info` and the documents go out again at once | `run`, `PublishOnline` |
| ONECTA cloud | `connected` is 1 until the first good poll, or 2 when the day's requests are spent; no document is published before it. In local mode devices known from an earlier run work | a read is tried 3 times, a failed poll again after 15 s with a growing pause; after 2 failed polls, or at once without authorization, `connected` is 1; a spent quota changes nothing | `pollOnce`, `noteCloudFailure`, `internal/daikin/client` |
| Faikin module | its values wait for the first cloud poll unless `devices.json` names the device; after 2 min of silence `online` is false | its last will sets `online` false; its broker down sets `connected` 1 within 15 s | `internal/coordinator/local.go`, `upstream.go` |
| Schedule file | missing: empty; damaged: the bridge runs without schedules; log, start report and page name the file | a failed save is refused and the old schedules stay | `NewEngine`, `Replace` |
| Free web port | logged as an error, tried again with a growing pause up to 30 s; the bridge goes on | does not apply | `internal/web` |
| Place for the token | missing token: new login needed | the token works in memory and is stored when it can be; the page says so | `TokenSource` |
| Clock and time zone | an unknown zone falls back to the system's | the change of summer time is handled | `internal/schedule` |
| Supervisor, systemd or Docker | the add-on manifest names no watchdog; systemd: `Restart=always` after 5 s; container: the user's restart policy, no health check in the image | the same | `addon/config.yaml`, `script/install.sh`, `Dockerfile` |

On a stop the loops and the commands (3 s) end first. Then a running token
refresh gets the rest of 9 s, at least 3 s, and beside it `connected` 0 and the end
of the broker connections 3 s together. Queued commands are dropped with a log line. systemd
waits 30 s, docker 10 s.

## Promises

| Event | What the documentation promises | Where |
| --- | --- | --- |
| Update of the add-on | token and schedules survive | `addon/DOCS.md` |
| Update from before 0.14 | every entity keeps id, name and history; topics of another instance are never touched | `README.md` |
| Restart inside a block | applied only within `SCHEDULE_CATCHUP` (1800 s) of its start, so a later manual change stays | `docs/schedule-design.md` |
| Summer time begins or ends | a switch point is due exactly once | `docs/schedule-design.md` |
| A unit is missing in the cloud | its schedules are never deleted | `docs/schedule-design.md` |
| Quota is spent | the last values stay available | `README.md` |
| Bridge stops or dies | `connected` becomes 0 | `README.md` |
| Backup and restore, full disk, damaged file, time to recover | not stated | |

## Growth

| What grows with time or use | Limit | Code |
| --- | --- | --- |
| Waiting writes, waiting Faikin states | 64 each; more are refused and logged | `New` in `internal/coordinator` |
| Cloud requests | the last fifth of the day's quota is for commands | `internal/daikin/client/budget.go` |
| Schedules in the file | not stated | `internal/schedule/model.go` |
| Reports | 20 per kind | go-bridgeui |
| Retained topics of devices that are gone | they stay, with `online` false, until the user clears them | `README.md` |
| `/opt/go-daikin2mqtt.bak.<time>` | the newest one | `script/install.sh` |
| Log | journal, Supervisor or Docker; the bridge writes no log file | |

## Checks that already run

The tests use a stub cloud and a broker in memory. None was found that uses a
real broker, loads a file an older release wrote, or runs for hours.

| Check | Covers | Does not cover |
| --- | --- | --- |
| `test` job: `TestHAIdentityUnchangedByTheTopicMigration` | ids and discovery topics against what 0.13.0 itself rendered | releases before 0.13 |
| `test` job: `TestLegacySweepClearsOnlyThisInstancesOldTopics`, `TestLegacySweepWaitsForTheFirstPicture`, `TestLegacySweepLeavesAFaikinServedDeviceAlone` | the clearing of 0.13 topics, next to a second instance | a connection lost during it |
| `test` job: `TestConnectedFollowsTheUpstream`, `TestConnectedInLocalModeFollowsTheFaikinLink` | cloud and Faikin go and come back | the start without a broker: `TestStartWaitsForTheBroker` |
| `test` job: `TestReconnectRepublishesTheCachedStatus`, `TestPublishOnlineRebuildsTheRuntimeOnEveryConnect` | the broker comes back | a real broker |
| `test` job: `TestRefreshOutlivesItsCaller`, `TestALoginDuringARefreshWins`, `TestSettleWaitsForTheRefresh` | a new refresh token is stored when the caller leaves or the process stops | a store that cannot be written |
| `test` job: `TestStoreSaveReplacesAtomically`, `TestStoreLoadRejectsInvalid` | the schedule file is replaced whole; damaged content is refused | a kill or a full disk during the write |
| `test` job: `internal/coordinator/resilience_test.go`, `internal/schedule/resilience_test.go`, `internal/daikin/auth/resilience_test.go` | devices that left, a silent module, refused publishes and subscriptions, a start without the cloud, failed switches, a token that cannot be saved | a real cloud, a real module |
| `test` job: `cmd/daikin2mqtt/run_test.go` | the whole daemon without its brokers, with a taken web port, with a damaged schedules file | |
| `test` job: `script/installcheck` | an update that runs out of space, does not start or cannot copy the login, with stubs for systemd | a real systemd, a real Supervisor |
| `test` job: `TestEngineCatchupWindow`, `TestClockChangeNights`, `TestRestartAfterTheClockJumped` | restarts around a switch point, nights of the clock change | a system clock that is wrong at start |
| `test` job: `TestTheDaysRequestsLeaveRoomForCommands` | the reserve of requests | the real quota |
| `test` job: `TestUnitNamesTheCatalogAndAWritablePlace`, `TestStateOfAHomeDirectoryIsKept`, `TestStorePathWithoutWriteAccessIsNamed` | lines of the unit, copying the old state | a run of the installer or the add-on |
| `lint`, `build` jobs, weekly `macos` | static checks, version numbers | behaviour in an outage |

## Accepted by decision

| Limit | Where it is recorded |
| --- | --- |
| A schedule deleted while the bridge is stopped leaves its switch | `README.md`; `claimedDeviceSegments` |
| Two instances on one account cannot be told apart | `README.md` |
| The discovery documents stay when `HASS_ENABLE` is switched off, and the topics when `MQTT_TOPIC` changes | `README.md` |
| After a restart within the catch-up time the bridge may switch off for an end that had passed before a change | `docs/schedule-design.md` |
| One failed poll does not lower `connected` | `cloudFailThreshold` |
| The restart command is refused in the add-on | `README.md` |

## Slices

The topic letters are those of the method's catalogue: A upgrade, B backup and
restore, C interrupted and refused writes, D start and stop, E lost
dependencies, F long runs, G locks and callbacks, H load, I notice and repair,
J delivery, L MQTT bridges. go-keba2mqtt and go-mtec2mqtt use the same numbers.

| # | Slice (event, process) | Files | Catalogue topics | Last audit |
| --- | --- | --- | --- | --- |
| 1 | Upgrade, downgrade or restore, with the files, options and retained topics of the older version | `internal/config/`, `internal/hass/`, `internal/layout/`, `internal/coordinator/legacy_sweep.go`, `internal/schedule/store.go`, `internal/daikin/auth/store.go`, `script/`, `addon/`, `Dockerfile` | A, B, J, L | 2027-01-01, b7a2f05 |
| 2 | The broker or Home Assistant goes and comes back, at start or while running | `cmd/daikin2mqtt/main.go`, `internal/coordinator/` | E, I, L | 2027-01-01, b7a2f05 |
| 3 | The cloud or a Faikin module goes and comes back, at start or while running, with commands in between | `internal/daikin/`, `internal/coordinator/`, `internal/faikin/` | E, H, I | 2027-01-01, b7a2f05 |
| 4 | The bridge starts, stops, crashes or cannot write | `cmd/daikin2mqtt/main.go`, `internal/daikin/auth/`, `internal/schedule/`, `internal/diag/`, `script/`, `addon/` | C, D, I, J | 2027-01-01, b7a2f05 |
| 5 | Months of running, with schedules, clock changes, token refreshes and callbacks that wait | `internal/schedule/`, `internal/daikin/`, `internal/coordinator/`, `internal/web/` | F, G, H | 2027-01-01, b7a2f05 |
