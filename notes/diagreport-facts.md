# Diagnostic reports — the signals (fact note)

Wave 4 of go-bridgeui `docs/concept-v1-diagnoseberichte.md`. What this
bridge can see when something fails, read from its own code (2026-12-19,
main `c9db968`); every code in `internal/diag/catalog.go` rests on one row
here. Line numbers are those of the branch `feat/diagreport`.

## Operations and their signals

| Operation | Where | Signal | Code |
| --- | --- | --- | --- |
| config load | `loadConfig` (`cmd/daikin2mqtt/main.go:512`) | `*config.ValidationError{Issues}` | `config-invalid` |
| credentials | `Config.CredentialsConfigured` (`internal/config/config.go:407`) | false: the bridge logs `daikin2mqtt.credentials_missing` and runs idle — no error | `oauth-client-missing`, from the startup Finding `oauth-client` |
| catalog load | `catalog.LoadFile` (`main.go:125`) | open / parse error | `catalog-invalid` |
| output broker, Faikin broker | `lifecycle.Start` (:186), `flife.Start` (:248) | go-mqtt `*mqtt.ReasonError`, TLS, net | `mqtt-*` (shared) |
| schedules | `schedule.NewEngine` (:344) | store / time-zone error | `schedule-invalid` |
| cloud poll | `pollOnce` (`internal/coordinator/coordinator.go:421`) | `client.GetDevices` (`internal/daikin/client/client.go:204`): `client.ErrScanIgnore` (deliberate skip after a write: no attempt), `client.ErrRateLimited` (429 / quota), `client.ErrCircuitOpen`, `auth.ErrReauthRequired` (invalid_grant, no refresh token, `errors.Join` with `auth.ErrNoToken` when no store exists), `*client.StatusError{Method, Status, Body}` (`statusErr`, :365: 401 after refresh, 5xx, other), net; `model.ParseDevices` error (`diag.BadData`) | `oauth-reauth-required`, `cloud-rate-limited`, `cloud-circuit-open`, `cloud-server-error`, `cloud-bad-response`, `cloud-unreachable` |
| cloud level | `cloudFailThreshold = 2` (`upstream.go:36`) | the level goes down at the second failed poll in a row | report at the 2nd failure (`diag.Attempts.FailAfter`); reauth and rate limit at once (`Immediate`) |
| rate limit | `Client.RateLimit()` | `RemainingMinute/LimitMinute`, `RemainingDay/LimitDay`, `RetryAfter` from the response headers | step attributes `ratelimit_*`, `retry_after` |
| Faikin state | `publishLocalState` (`internal/coordinator/local.go:265`) → `faikinState` | `{"up":false}` without AC fields = the module's Last Will; AC document with `online:false` = the module cannot reach the indoor unit; a heartbeat without AC fields says nothing | `faikin-unreachable`, `faikin-unit-offline` (one per module, `FailAfter 1`) |
| set | `handleWrite` / `rejectWrite` (`coordinator.go:951`) | the bridge's own refusal event: `write_not_settable`, `write_unknown_topic`, `write_bad_value`, `write_no_mode`, `write_bad_*`, `write_not_local`, `schedule_*` | `characteristic-not-settable`, else `command-unroutable` (`*diag.Refusal{Event}`) |
| set queue | command route (`coordinator.go:813`) | `write_queue_full`: the 64-slot write queue is full, the command is dropped | `write-queue-full` |
| set write | `patch_failed` (:1047, :1093, `climate.go:473`), `Client.Patch` (`client.go:285`) | `*client.StatusError` with ONECTA's body (`PATCH` < 500, not 401: refused), 5xx, 401, rate limit, circuit, net | `write-refused`, `cloud-*`, `oauth-reauth-required` |
| local write | `applySet` (`backend.go`), `local_fan_failed`, `local_swing_failed`, `faikin_restart_failed` (`local.go:67`) | Faikin broker publish error (`diag.FaikinWrite`) | `faikin-write-failed` |
| readback | the last cloud poll | ONECTA serves stale data for `SCAN_IGNORE` after a PATCH; the section says so | the command report's "Characteristic in the last cloud snapshot" after 3 s |

ONECTA's error body is ONECTA's own; the bridge does not interpret it
beyond its HTTP status.

## What a report never carries

- `CLIENT_SECRET`, `MQTT_PASSWORD`, `WEB_PASSWORD`, the Faikin broker
  password (`diag.Secrets`; added to the redactor once the config is read).
- The access token: the cloud client gets it through `redactingTokens`
  (`main.go`), which tells the redactor each one it hands out. The refresh
  token never leaves `internal/daikin/auth`, which does not log; the token
  endpoint's error carries only its `error_description`. The keys `token`, `access_token`, `refresh_token`, `client_secret`,
  `code_verifier`, `password`, `secret` are masked by key.
- Hashed in the public variant: ONECTA device IDs, names, serial numbers,
  MAC addresses, SSIDs and IP addresses of the snapshot, the Faikin host
  (`identifiers`, `Identify("device", …)`).

Before this branch the console log had no redaction (plain `TextHandler`);
no log line carried a secret, so masking is defence in depth.

## Log subjects

The capture finds a report's log by the subject attribute: the cloud
client's and the poll's lines carry `subject=cloud`; the refusals and
`local_parse_failed` carry `device=<ONECTA id>`.

## Learn recording

`Onboarding.Watch` only listens to the polls (no extra request, quota):
its resolution is `PollInterval` (`REFRESH_DAY_INTERVAL` /
`REFRESH_NIGHT_INTERVAL`). Not shortened during a recording yet.

## Storage and install

`DAIKIN_DATA_DIR` (the add-on's `script/run.sh` sets `/data`) →
`<dir>/diagreports`, else `$XDG_STATE_HOME/daikin2mqtt` or
`~/.local/state/daikin2mqtt`.
