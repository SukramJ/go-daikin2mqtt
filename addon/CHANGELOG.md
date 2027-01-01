<!--
Home Assistant renders this file as the add-on changelog in its UI.
Keep entries condensed; the full history lives in the repository's
top-level changelog.md. Newest version first.
-->

# 0.25.0 (2027-01-01)

Switch on **Watchdog** on the add-on's page, so that Home Assistant starts the
add-on again after a crash.

- The web page is there before the MQTT broker and says when the broker is
  missing.
- An unusable schedules file no longer stops the add-on; the page names it. A
  scheduled switch that fails is tried again within `schedule_catchup`.
- An entity is no longer deleted when a poll lacks its value or the operation mode
  changes. A device that left your Daikin account becomes unavailable and keeps
  its history until you delete it.
- Local mode works after a restart before the Daikin cloud answers.
- A failed poll is repeated after 15 seconds instead of a whole interval.
- The poll intervals accept 30 to 86400 seconds; a smaller value used to stop the
  add-on.
- Library updates: go-bridgeui v0.13.0, go-hamqtt v0.47.0,
  go-mqtt v1.10.1, go-ha-catalog v0.6.3.

# 0.24.0 (2026-12-30)

- **Check schedule blocks with "At block end: switch off".** The option was
  stored but not carried out. From now on the unit goes off at the end of such a
  block when no other block follows.
- **Connecting the Daikin account** works in the Home Assistant panel as before.
  Through a mapped port it needs `web_user` and `web_password`. An account that
  is already connected stays connected.
- Changed: the last fifth of the day's cloud requests is kept for commands and
  schedules. Until requests are free again the bridge polls only now and then
  and the last values stay.
- Changed: a `set` for a device the last poll did not return is refused.
- Fixed: a scheduled block with the mode "Auto" is carried out; when a block of
  a schedule of higher priority ends, the schedule below it takes over again;
  switch points on the nights the clocks change are carried out once.
- Fixed: a new token is stored also when the page that asked for it is closed,
  and closing the tools page no longer pauses the cloud.
- Fixed in local mode: a Faikin module that is gone stays offline.

# 0.23.0 (2026-12-30)

- **A mapped port needs a password.** Without `web_password` the web UI is
  served through the Home Assistant panel only. If you open it by a port
  assigned under *Network*, or your `redirect_uri` leads to that port through a
  reverse proxy, set the new options `web_user` and `web_password`; the panel
  then asks for them too. With an empty `redirect_uri` there is nothing to do.
- Changed: requests that change something on the web UI's API have to come from
  the page itself. Reload a page that was open during the update.
- Changed: the public variant of a diagnostic report also hashes the broker, the
  logins, the host name, the Wi-Fi network and the names of all devices, also
  when the start fails.
- Fixed: a password, a login, a topic or a client ID that
  looks like a number or a switch was rewritten, `0815` to `815`, `1.50` to
  `1.5`, `TRUE` to `true`. If your MQTT topic, discovery prefix or client ID
  does, the bridge now uses it as you typed it: set the shorter form to keep
  the topics you have.
- Library updates (go-bridgeui 0.11.0, go-hamqtt 0.46.0, go-mqtt 1.10.0).

# 0.22.0 (2026-12-24)

- Fixed: schedules of a heat pump or boiler with a hot water tank switched the
  tank instead of the room heating. Check the schedules of such a device after
  the update. Its refresh button and schedule sensors move to the room
  heating's topics; entities and their history stay.
- Fixed in local mode: outdoor temperatures below zero were shown as 0 °C;
  automatic and fan-only were shown as "off"; the fan speeds 1 to 5 and quiet
  were not shown; the compressor frequency stayed at 0 with Faikin firmware
  from December 2026 on; comfort airflow with horizontal swing was shown as
  "stop"; switching the hot water tank switched the whole unit.
- Local mode: demand control can be set from 30 % (was 40 %).
- Documentation: which readings of a multi-split appear per indoor unit and
  which once per outdoor unit; the cleanup topics of Faikin's own discovery.
- The heads of the files name the project's authors;
  `THIRD-PARTY-NOTICES.md` replaces `NOTICE`.
- Library updates (go-bridgeui 0.7.1, go-hamqtt 0.45.1, go-ha-catalog 0.6.2,
  go-mqtt 1.9.2): a diagnostic report that could not be written to disk opens
  all the same, and the page gives the right advice for a command the bridge
  cannot route and for a finished recording.

# 0.21.0 (2026-12-20)

- Diagnostic reports: every failed start, cloud poll, Faikin connection or
  `set` leaves a report with a stable code, who acts and what to try,
  without the client secret, tokens or passwords; kept in
  `/data/diagreports`.
- Web UI: new Diagnostics section (download, "Open issue" with the form
  prefilled), device profile and learn recording for units with missing
  values.
- MQTT: `maintenance/set/report` cuts a device profile,
  `maintenance/report` carries the newest report's head.
- Library updates (go-bridgeui 0.7.0, go-hamqtt 0.45.0).

# 0.20.0 (2026-12-13)

- Library updates (go-hamqtt 0.44.0, go-ha-catalog 0.6.1 for Home Assistant
  2026.12.2, go-mqtt 1.9.1, go-bridgeui 0.4.1).
- The 32-bit (armv7) add-on, image and release targets are dropped.
- Built with Go 1.27.5.

# 0.19.0 (2026-12-02)

- Library updates (go-hamqtt 0.42.0, go-mqtt 1.9.0, go-ha-catalog 0.5.0 for
  Home Assistant 2026.11.3).
- A short MQTT broker outage no longer trips the publish circuit breaker, and
  the breaker is reset on every reconnect, so the first values after a
  reconnect go out at once.
- The discovery cleanup subscribes `homeassistant/+/+/config` and
  `homeassistant/+/+/+/config` instead of `homeassistant/#`; a broker ACL that
  allows `homeassistant/#` still covers both.
- A command with an empty value (`{"val":""}`) is ignored like an empty payload.

# 0.18.0 (2026-10-27)

- The web UI now looks like Home Assistant: in the add-on panel it follows
  your Home Assistant theme (colours, light/dark, custom themes); opened
  directly it uses Home Assistant's default colours. The sidebar entry is
  now called **Daikin**.

# 0.17.0 (2026-10-26)

- The web UI's front page is now the dashboard all go-*2mqtt bridges share:
  every unit's values live, the settable ones as controls (through the same
  path as an MQTT set), cloud, login and rate-limit status — without extra
  cloud requests. Login, raw cloud data, weekly schedules and the PATCH test
  are on the tools page, linked from its navigation.
- TLS to the MQTT broker: new options `mqtt_tls`, `mqtt_tls_ca` and
  `mqtt_tls_insecure`. Put a private CA bundle under `/ssl` or `/share` and
  name it in `mqtt_tls_ca` (e.g. `/ssl/ca.crt`); set `mqtt_port` to the
  broker's TLS port (usually 8883). With `mqtt_server` empty, a Home Assistant
  MQTT service that reports TLS is now connected over TLS. In local mode with
  `local_faikin_server` empty the Faikin traffic then shares that TLS
  connection. Nothing changes for existing plaintext setups.

# 0.16.0 (2026-10-12)

- One bad discovery component no longer withholds a whole device document: it
  is logged and left out, the rest of the device is published.
- Dependency: go-hamqtt 0.37.0.

# 0.15.0 (2026-10-11)

- Local mode: a *Restart Faikin module* button per mapped indoor unit
  (entity category *config*) sends the module's own
  `command/<host>/restart`. It replaces the restart button of Faikin's
  redirected HA discovery. The module is back after about six seconds; the
  humidity sensor briefly reads 0 until the module reports it again.

# 0.14.1 (2026-10-06)

Fixes for 0.14.0; updating needs no other action.

- The scheduler's enable switches showed no state (*unknown*); they now
  work like every other switch.
- A cleared value (an error code that went away, the next change of a
  disabled schedule) now shows as *unknown* instead of the old value.
- In local mode, every cloud poll no longer briefly clears the
  Faikin-provided values, and the start-up clean-up no longer clears a
  device's availability before its Faikin module reported.
- A single failed or rate-limited cloud poll no longer makes every entity
  unavailable; a rate limit keeps the last values, other failures count
  from the second poll in a row.

# 0.14.0 (2026-10-06)

- **Every MQTT topic changes** to the mqtt-smarthome 2.0 convention:
  `daikin/status/…` and `daikin/set/…` instead of `…/state` and `…/set`,
  and `daikin/connected` (`0`/`1`/`2`) instead of `daikin/bridge/status`.
  **Home Assistant entities are unaffected** — ids, names, areas and
  history are kept. Node-RED flows, dashboards and scripts reading raw
  topics must be updated (see the add-on documentation).
- Every value is a JSON object `{"val","ts","lc"}`: power and switches are
  `true`/`false`, enums are tokens (`cooling`) instead of localized labels.
  Commands take the plain value or `{"val": …}`, at QoS 1.
- Entities now go unavailable when a device is unreachable
  (`daikin/status/<device>/online`), not only when the add-on stops.
- New `daikin/info` and maintenance topics (log level, stats), with the
  new options `mqtt_maintenance` and `mqtt_stats_interval`. Restart over
  MQTT is refused in the add-on. Anyone who may publish on the broker can
  change the log level — keep its ACLs tight or turn maintenance off.
- The retained topics 0.13 left are cleared on start; another
  instance's topics are never touched. `mqtt_topic` is what keeps two
  instances apart — give a second one a different name.

# 0.13.0 (2026-10-02)

- **Built with Go 1.27.1** (Docker image, add-on image and CI). Nothing
  changes at runtime.
- **Library updates:** go-mqtt 1.6.0, go-ha-catalog 0.3.0 and go-hamqtt
  0.35.0, the releases built on Go 1.27.
- Otherwise internal clean-ups only: no entities, topics, payloads or
  options change.

# 0.12.0 (2026-09-14)

- **New option `mqtt_client_id`.** The MQTT client identifier used to be
  a compile-time constant, so two daemons on one broker disconnected
  each other in a loop. Existing installations are unaffected: the
  option defaults to the value used before it existed.
- **A second instance no longer removed the first's thermostats and
  refresh buttons.** Those 24 discovery payloads carry no state topic,
  so the "is this mine?" rule fell back to a prefix every installation
  shares.
- **The climate fan dropdown no longer reads `unknown` in local mode.**
  The Faikin fan speed was translated through Daikin's *humidification*
  vocabulary instead of its fan-speed one, so every numbered speed was
  dropped. Cloud-only installations were unaffected.
- Shared outdoor-unit entities no longer depend on the order the cloud
  returns devices in.
- Home Assistant discovery now publishes **one retained document per
  device** instead of one config per entity. Upgrading needs no action:
  entities keep their ids, names, icons, areas and history. If the
  add-on is stopped mid-migration the entities disappear until it
  starts again, which redoes the migration by itself.
- An entity removed from a device (a deleted weekly schedule,
  `local_mode` turned off, a catalogue change) is now actually removed
  from Home Assistant instead of lingering as a phantom that still
  reads "available".
- A broker restarted without its retained store now gets the discovery
  documents back on the next connect, instead of staying empty until
  the entity set happened to change.
- **Two daemons on one broker no longer delete each other's weekly
  schedule switches.** The switches sat on a topic and a Home Assistant
  device that every installation shares, so each instance removed the
  other's from the entity registry and put its own back, indefinitely.
  Side effect for a single instance: a schedule deleted while the
  add-on is stopped leaves its switch behind to remove by hand;
  deleting a schedule in the web UI works as before. Run one instance
  per ONECTA account per MQTT topic.
- **Downgrading to 0.11.x or earlier requires clearing the retained
  device documents first** — see "Home Assistant discovery and rolling
  back" in the documentation tab.

# 0.11.0 (2026-08-16)

- The MQTT client library go-mqtt moves to 1.3.0, an audit release that
  fixed 42 findings. Nothing changed in the bridge itself.
- Reconnects back off when the broker drops a connection right after
  accepting it, instead of redialling at full speed; a stable
  connection that drops still reconnects immediately.
- The publish circuit breaker only opens on real broker trouble now,
  not on locally rejected topics or options.

# 0.10.3 (2026-08-13)

- The Home Hub is no longer offered when picking a device for a schedule — a
  gateway has no climate control to set.
- The outdoor unit is simply called "outdoor unit" instead of carrying its
  serial number.
- The UI assets are now fingerprinted by content, so a browser also picks up
  changes in builds between releases.

# 0.10.2 (2026-08-13)

Security: two findings from the repository's code scan, both in the web UI.

- The OAuth error page now escapes the values the identity provider echoes back
  using a context-aware template instead of a hand-written escaper.
- The ingress path header is validated more strictly: `/\host` is read by
  browsers as another host, and was previously accepted, which allowed an
  off-site redirect after login.

Neither is exploitable without a crafted link or control of the proxy in front
of the add-on, but both were real gaps.

# 0.10.1 (2026-08-13)

Fix: **the UI kept looking unchanged after an update.**

- The add-on's stylesheet and script were served without cache validators, so
  browsers kept using the previous copy after an upgrade and UI fixes appeared not
  to ship. They now revalidate against the build version. If the schedule view
  still looks wrong after this update, reload once with Ctrl-Shift-R.
- An empty orange bar above the calendar (the conflict banner) is gone.
- The weekday buttons read Mo/Di/Mi/… instead of the ambiguous single letters.
- The calendar now names the unit it belongs to, so it is never unclear which
  device is being edited.
- The rate-limit panel no longer shows "undefined / undefined".

# 0.10.0 (2026-08-13)

New: **the outdoor unit can be scheduled.**

- Silent mode, eco and the power limit act on the shared compressor rather than
  on one room, so they now have their own schedule type. An outdoor schedule
  targets the outdoor unit and its settings reach every indoor unit on it.
- Each setting can be left alone, so a night block can switch on the silent
  mode without also changing the power limit.
- The outdoor units appear in the calendar's device picker, and two new
  diagnostic sensors report the active outdoor block and its next change.
- Existing schedules are unaffected and keep working as indoor schedules.

# 0.9.1 (2026-08-13)

Fix: **the Schedules view showed no selection.**

- The toggle buttons in the schedule editor (device picker, weekdays, mode,
  state) were rendered unstyled, so it was invisible which device was selected
  or which weekdays a block covered. They are styled again.
- The device picker no longer offers the Home Hub, which has no climate control
  and therefore cannot be scheduled.

# 0.9.0 (2026-08-13)

New: **weekly schedules.** A seven-day programme run by the add-on itself,
edited in a calendar view and switchable from Home Assistant. Off by default —
turn on the `schedule_enable` option.

- Blocks set power, mode and setpoint **at their start**; the state holds until
  the next block, so a change you make by hand stays until then.
- Several schedules can target the same device and are layered by **priority**,
  so a base programme can be overridden by "home office" or "holiday" that you
  switch on when needed.
- Every schedule becomes a **switch** entity under the new device
  *daikin2mqtt Scheduler*, and each climate device gains *Active schedule* and
  *Next schedule change* sensors — so schedules can be driven from ordinary HA
  automations.
- On devices mapped for local-first mode the switching goes to Faikin and
  consumes **no ONECTA requests** at all.
- The calendar warns when two units on one outdoor unit are scheduled to heat
  and cool at the same time.
- Schedules are stored on `/data` and survive add-on updates. New options:
  `schedule_enable`, `schedule_timezone`, `schedule_catchup`.

# 0.8.2 (2026-07-20)

Fix: **fan speed and refrigerant temperature are shown per indoor unit again.**

- Both readings had been collapsed into single aggregated sensors on the
  outdoor unit, hiding the individual units' values. Each indoor unit now gets
  its own diagnostic `fan_speed` (rpm) and `refrigerant_temperature` (°C)
  sensors; the misleading outdoor aggregates are removed automatically.

# 0.8.1 (2026-07-19)

Fix: **the Eco mode switch no longer snaps back to off.**

- Indoor units in standby accept the econo command but never confirm it on the
  serial bus, so the switch reverted to off after two minutes even though the
  Daikin app showed eco on everywhere. The daemon now latches the last reliably
  known eco state per outdoor unit: running units remain the truth, and while
  the whole group is off the latched value stays in effect.

# 0.8.0 (2026-07-19)

Fix: **turning one indoor unit on no longer switches on the others.**

- The multi-split mode sync now only adjusts units that are **already running**
  in the opposite direction (heating vs cooling/dry) — the last command wins.
  Units that are off stay off (on the local Faikin path the `mode` command
  force-powers a unit on, so the old blind sync switched on the whole house).
- `auto`/`fan only` no longer trigger or receive a mode sync.

# 0.7.0 (2026-07-14)

New: a **manual refresh button** on the outdoor unit.

- **Refresh from cloud / Aus Cloud aktualisieren** — pressing it runs one poll
  cycle immediately (fetch all devices from the ONECTA cloud and republish every
  entity state), instead of waiting for the next scheduled poll. One button per
  outdoor unit.
- To protect the ONECTA daily request quota, a press within 30s of the last poll
  is ignored, and presses during a running poll are merged into one refresh.

# 0.6.0 (2026-07-07)

Hardening release — security/robustness audit of the whole codebase, all
confirmed findings fixed. No new dependencies, no config changes.

- **Security:** web-UI request timeouts (slow-body/idle-connection
  exhaustion), OAuth login state store capped at 128 pending entries,
  `POST /api/patch` requires `Content-Type: application/json` (CSRF),
  ONECTA PATCH URL segments path-escaped, `NaN`/`Inf` write payloads
  rejected and local `demand_control` range-checked (0–100).
- **Fixed:** a stalled cloud/token endpoint could freeze the daemon forever
  (HTTP clients now have a 60s timeout); crash-loop when a device exposes a
  climate control without a power point; retained `.../set` commands were
  re-applied on every reconnect/restart; a failed Home Assistant discovery
  publish was never retried until the entity set changed; Faikin state
  handling no longer blocks the MQTT read loop.

# 0.5.1 and earlier

See the full history in
[changelog.md](https://github.com/SukramJ/go-daikin2mqtt/blob/main/changelog.md).
