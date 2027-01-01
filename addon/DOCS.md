# go-daikin2mqtt add-on

## Quickstart

For a standard Home Assistant install with the Mosquitto broker, only two
options are required:

1. Create an application in the
   [Daikin Developer Portal](https://developer.cloud.daikineurope.com) and copy
   its **Client ID** and **Client secret** into `client_id` / `client_secret`.
2. Leave **`mqtt_server` empty** — the add-on auto-connects to the Home
   Assistant MQTT broker (like zigbee2mqtt), and `hass_enable` is on by
   default, so devices appear automatically via MQTT discovery.
3. **Start** the add-on, open its **Web UI**, and click **Connect to Daikin**
   for the one-time OAuth login.

> **Redirect URI:** Daikin requires an **HTTPS** redirect URI registered in the
> portal. Leave the `redirect_uri` option empty: the add-on then derives the
> URL from the request, which behind Ingress is its external HTTPS address. Open
> the Web UI through that address, click **Connect to Daikin** once, and
> register the value the log prints as `web.oauth_redirect_uri`. Set the option
> only to use another HTTPS URL that forwards to the add-on's `:8080`; that
> needs a mapped port and with it `web_user` and `web_password` (see
> "Opening the web UI by a port" below).

Everything else has sensible defaults; use the reference below to fine-tune.

## Options reference

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `client_id` | str | `""` | Daikin ONECTA OAuth2 client ID (Daikin Developer Portal). Required for cloud access, but the add-on still starts without it (UI shows "not configured") so you can configure it after install. |
| `client_secret` | password | `""` | Daikin ONECTA OAuth2 client secret. Same as above — required to connect, optional to start. |
| `redirect_uri` | str | `""` | OAuth2 redirect URI registered for your client in the Daikin portal. **Leave empty** to auto-derive it from the request — behind Ingress this becomes the add-on's external HTTPS ingress URL, logged at login time (`web.oauth_redirect_uri`) so you can register that exact value. Set a value only to override, e.g. a dedicated HTTPS reverse-proxy or tunnel URL; `web_user` and `web_password` are then required, otherwise the add-on refuses the return from the Daikin login. |
| `mqtt_server` | str | `""` | MQTT broker hostname. **Leave empty** to auto-use the Home Assistant MQTT broker (the configured MQTT integration / `core-mosquitto`). Set a value only to point at a different broker. |
| `mqtt_port` | int | `1883` | MQTT broker port. Only used when `mqtt_server` is set; the auto-detected broker brings its own port. |
| `mqtt_login` | str | `""` | MQTT username. Only used when `mqtt_server` is set (auto-detect supplies credentials). |
| `mqtt_password` | password | `""` | MQTT password. Only used when `mqtt_server` is set. |
| `mqtt_tls` | bool | `false` | Connect to the broker over TLS. Only used when `mqtt_server` is set — with `mqtt_server` empty the add-on follows the Home Assistant MQTT service, TLS included. Set `mqtt_port` to the broker's TLS port (usually `8883`) as well. See "TLS to the MQTT broker" below. |
| `mqtt_tls_ca` | str | `""` | Path of a PEM CA bundle for a broker signed by a private CA, e.g. `/ssl/ca.crt` or `/share/mqtt/ca.crt` (both folders are mapped read-only). Replaces the system trust store for the broker. A file that cannot be used stops the add-on with an error naming it. |
| `mqtt_tls_insecure` | bool | `false` | **Dangerous.** Skip verification of the broker certificate — the connection is then open to a man-in-the-middle. Explicit opt-in only, logged as a warning at startup. Cannot be combined with `mqtt_tls_ca`. |
| `mqtt_topic` | str | `daikin` | Instance name every MQTT topic starts with (`daikin/status/…`, `daikin/set/…`, `daikin/connected`, `daikin/info`). **It is the only thing that keeps two instances apart on one broker** — a second go-daikin2mqtt against the same broker needs a different name, or both write the same topics. No `+`, `#` or leading `$`. |
| `mqtt_client_id` | str? | `daikin2mqtt` | MQTT client identifier. A broker disconnects the session it already holds when a second client presents the same id, so two instances on one broker must differ here. Leave empty unless you run more than one. |
| `mqtt_maintenance` | bool | `true` | Maintenance topics: `<mqtt_topic>/maintenance/set/loglevel` (`error`/`warn`/`info`/`debug`), the periodic `<mqtt_topic>/maintenance/stats`, and `…/set/restart`, which the add-on refuses (the Supervisor does not restart an add-on that exits cleanly). `…/set/report` with a device id cuts its device profile report, and the retained `<mqtt_topic>/maintenance/report` carries the head of the newest diagnostic report for a notification. **Anyone who may publish on the broker can change the log level** — keep the broker's ACLs tight or turn this off. |
| `mqtt_stats_interval` | int | `60` | Seconds between `<mqtt_topic>/maintenance/stats` publishes; `0` switches them off. |
| `hass_enable` | bool | `true` | Publish Home Assistant MQTT discovery so devices and entities appear automatically. On by default — leave enabled for the normal HA experience; disable only to manage entities manually. |
| `language` | list(en\|de) | `en` | UI / entity naming language. |
| `web_enable` | bool | `true` | Enable the diagnostic web UI / OAuth flow (required for Ingress login). |
| `web_user` | str | `""` | User the web UI asks for. Only together with `web_password`: with one of the two alone the add-on stops with a message in the log. |
| `web_password` | password | `""` | Password the web UI asks for, in the Home Assistant panel too. **Leave both empty** unless you open the UI by a mapped port; without a password only the panel is served. See "Opening the web UI by a port" below. |
| `refresh_day_interval` | int | `600` | Seconds between cloud polls during day hours, at least 30. After a failed poll the next one comes sooner, 15 seconds later at first. |
| `refresh_night_interval` | int | `1800` | Seconds between cloud polls during night hours, at least 30. |
| `local_mode` | bool | `false` | Read and control the indoor units over their local **Faikin / Faikout** MQTT interface instead of the ONECTA cloud. Requires `local_device_map`. See "Local-first mode" below. |
| `local_faikin_server` | str | `""` | MQTT broker the Faikin modules publish to. **Leave empty** to use the same broker as the daemon (the common case — the existing connection is reused). |
| `local_faikin_port` | int | `1883` | Faikin broker port. Only used when `local_faikin_server` is set. |
| `local_faikin_login` | str | `""` | Faikin broker username. Empty → falls back to the main MQTT username. |
| `local_faikin_password` | password | `""` | Faikin broker password. Empty → falls back to the main MQTT password. |
| `local_faikin_prefix` | str | `Faikout` | **Deprecated and ignored.** The Faikin command topic is always `command/<host>/<setting>` (the firmware convention). |
| `local_device_map` | list(str) | `[]` | Maps each ONECTA device to its Faikin host as `deviceID=Faikin host` entries (e.g. `00000000-…=Klima GA`). Only mapped devices are driven locally. See below. |
| `multisplit_mode_sync` | bool | `true` | Propagate a heat/cool change to the other running indoor units of the same outdoor unit (a standard multi-split cannot cool and heat at once). |
| `multisplit_outdoor_aggregate` | bool | `true` | Surface outdoor-shared settings (outdoor silent, eco, demand) as one entity per outdoor unit, fanning writes out to every member unit. |
| `schedule_enable` | bool | `false` | Run weekly schedules: a seven-day programme edited in the add-on's calendar view. Each schedule also becomes a Home Assistant switch. See "Weekly schedules" below. |
| `schedule_timezone` | str | `""` | IANA zone the schedules' wall-clock times are read in (e.g. `Europe/Berlin`). **Leave empty** to use the system zone, which under Home Assistant is the Supervisor's — normally what you want. |
| `schedule_catchup` | int | `1800` | Seconds after a missed switch point (a block start, a return to the schedule below or a switch-off at a block's end) during which it is still carried out. Covers a restart that interrupted a switch without overwriting a manual change made hours ago. A switch that fails is tried again after five minutes at the latest, within this time. `0` means the default. |
| `enforce_mutual_exclusive` | bool | `true` | Powerful and eco cannot run together (both act on the shared outdoor compressor). Turning eco on clears powerful. Turning powerful on suspends eco group-wide and remembers it; when powerful ends (manually or after the 20-minute hardware timeout) eco is restored, since the hardware does not restore it itself. |

### Opening the web UI by a port

Normally the web UI is opened through the Home Assistant panel (Ingress), which
needs no port and no password. As long as `web_password` is empty, the add-on
serves nothing else: a port assigned in the **Network** tab answers with
"this page does not serve your address".

To open the UI by a mapped port, or to let a reverse proxy or tunnel forward to
it, set both `web_user` and `web_password`. The panel then asks for them too.
The same holds for a `redirect_uri` that leads to the port: after the Daikin
login the browser returns to that address, is asked for the user and the
password there, and the login completes. Without them the return is refused and
the add-on gets no authorization.

### TLS to the MQTT broker

With `mqtt_server` empty the add-on uses the Home Assistant MQTT service and
connects over TLS exactly when that service reports TLS. For a broker of your
own set `mqtt_server`, `mqtt_tls: true` and `mqtt_port` (usually `8883`).

If the broker's certificate is signed by a private CA, put the CA bundle (PEM)
in Home Assistant's `/ssl` folder (e.g. `/ssl/ca.crt`) or under `/share`
(e.g. `/share/mqtt/ca.crt`) — the add-on maps both read-only — and name it in
`mqtt_tls_ca`. That bundle then replaces the system trust store for the
broker. `mqtt_tls_insecure` switches verification off instead; use it only to
diagnose, never permanently.

TLS covers the main broker. In local mode with `local_faikin_server` empty the
Faikin traffic shares that TLS connection (`local_faikin_port` is then not
used). A separate Faikin broker (`local_faikin_server` set) stays plain MQTT.

Fixed by the add-on (not user-configurable): the token store lives at
`/data/token-store.json`, the schedules at `/data/schedules.json` (both survive
add-on updates), and the web UI binds to `0.0.0.0:8080` for Ingress.
The OAuth callback is served on that same port; the externally registered
address is the `redirect_uri` option above.

## MQTT topics (0.14 and later)

Since 0.14 the add-on follows the
[mqtt-smarthome 2.0](https://github.com/mqtt-smarthome/mqtt-smarthome/blob/master/SPEC.md)
topic convention. **Home Assistant entities are unaffected** — they keep their
identity and are re-pointed automatically. Anything else reading the raw topics
(Node-RED, dashboards, scripts) has to move:

| 0.13 and earlier | 0.14 |
| --- | --- |
| `daikin/<uuid>/<emb>/<key>/state` | `daikin/status/<uuid>/<emb>/<key>` |
| `daikin/<uuid>/<emb>/<key>/set` | `daikin/set/<uuid>/<emb>/<key>` |
| `daikin/scheduler/<id>/enabled/state` · `…/set` | `daikin/status/scheduler/<id>/enabled` · `daikin/set/scheduler/<id>/enabled` |
| `daikin/bridge/status` (`online`/`offline`) | `daikin/connected` (`0` gone, `1` cloud/Faikin unusable, `2` operational) |
| — | `daikin/status/<uuid>/online`, `daikin/info`, `daikin/maintenance/…` |

Every value is now a JSON object, `{"val": …, "ts": …, "lc": …}`, with real
booleans (power is `true`/`false`), numbers, and stable tokens instead of
localized labels (`cooling`, not `Kühlen`). Commands take the plain value or
`{"val": …}`. The add-on clears the retained 0.13 topics of its own devices
on start; another instance's topics are never touched. Details in the
[README](https://github.com/SukramJ/go-daikin2mqtt#mqtt-topics).

## Home Assistant discovery and rolling back

The add-on publishes **one retained discovery document per Home
Assistant device** (`homeassistant/device/<node id>/config`). Upgrading
needs no action — the previous per-entity configs are retracted
automatically and every entity keeps its identity, so entity ids,
names, icons, areas and history are unaffected.

Downgrading to **0.11.x or earlier** does need one step: Home Assistant
refuses the old per-entity configs while a device document for the same
entities is still retained. Clear the documents first, once per device.
Take each topic **verbatim** from the add-on log — the node id is
derived from the device identifier, not the raw ONECTA device id:

```
INFO coordinator.discovery_bundle_published topic=homeassistant/device/daikin_00000000-.../config components=16
```

Then, from a machine that can reach the broker:

```bash
mosquitto_pub -h <broker host> -p 1883 -u <user> -P <password> \
  -t 'homeassistant/device/<node id>/config' -r -n
```

The Supervisor's Mosquitto broker **requires credentials**; use the
same user and password the add-on's `mqtt_*` options use (or the
Mosquitto add-on's configured login). `-r -n` publishes an empty
retained payload, which is what clears a retained topic — without `-r`
nothing is cleared.

## Weekly schedules (optional)

Turn on `schedule_enable` and a **Schedules** section appears in the add-on UI: a
seven-day calendar per device, and the list of schedules with their switches.

- A **block** occupies a time range and sets power, mode and setpoint **at its
  start**. The state holds until the next block, so a change you make by hand (in
  Home Assistant, the Daikin app or on the remote) stays until then. Leave the
  setpoint on "leave alone" for a block that should only switch on/off or change
  the mode.
- **Several schedules can target the same device.** The highest `priority` wins,
  so a base programme (priority 0) can be overridden by "home office" or
  "holiday" (higher priority) that you switch on when needed — the covered blocks
  stay visible as hatching in the calendar.
- Every schedule becomes a **switch** entity under the device
  *daikin2mqtt Scheduler*, so `holiday on when everyone leaves` is an ordinary HA
  automation. Each climate device also gets an *Active schedule* and a *Next
  schedule change* sensor.
- On devices mapped for **local-first mode** the switching goes to Faikin, so it
  costs no ONECTA requests at all. For cloud devices a block change costs up to
  three requests per device.
- The **outdoor unit** has its own schedule type. Silent mode, eco and the
  power limit act on the shared compressor rather than on one room, so an
  outdoor schedule sets them once for the whole unit and they fan out to every
  indoor unit on it. Each setting can be left alone, so a night block can
  enable the silent mode without also changing the power limit.
- The schedules are stored in `/data/schedules.json` and survive add-on updates.
- **If you run a second go-daikin2mqtt against the same broker**, its schedule
  switches sit on the same topics and the same *daikin2mqtt Scheduler* device as
  this one's — the names are identical in every installation. Since 0.12 neither
  instance removes the other's switches. The one side effect: a schedule deleted
  while the add-on is **stopped** leaves its switch behind as an entity to remove
  by hand. Deleting a schedule in the UI removes it as before.

## Local-first mode (optional)

If your indoor units have local **Faikin / Faikout** (revk/ESP32) modules, the
add-on can read and control them over their local MQTT interface instead of the
rate-limited ONECTA cloud. This also surfaces settings the cloud does not expose
for some units (econo, streamer, outdoor silent, demand).

Enable it with:

- `local_mode: true`
- `local_faikin_server`: leave **empty** if the Faikin modules publish to the
  same broker as the add-on (the common case); set it only for a separate broker
  (then also set `local_faikin_login` / `local_faikin_password` if it differs).
- `local_device_map`: one `deviceID=Faikin host` entry per unit, e.g.

  ```yaml
  local_device_map:
    - "00000000-0000-4000-8000-00000000b001=Klima GA"
    - "00000000-0000-4000-8000-00000000b002=Klima SZ"
  ```

  Find each **device ID** in the web UI (the dashboard's device picker, or the raw cloud data page); the
  **Faikin host** is the module's hostname (its `state/<host>` topic).

The cloud connection is still used to bootstrap the device list and Home
Assistant discovery and for anything Faikin does not expose. The `multisplit_*`
options govern settings physically shared across one outdoor unit (heat/cool
mode consistency, outdoor silent / eco / demand as one entity with write fan-out);
leave them on for a multi-split.

> **Note:** on a multi-split, an outdoor-unit setting (outdoor silent, eco,
> demand) is applied by the **active** indoor unit; the add-on fans the command
> out to all units and shows the aggregated state, so the single entity reflects
> the whole outdoor unit. Of the **readings**, power draw and lifetime energy
> totals appear per indoor unit and as a sum per outdoor unit, compressor
> frequency and outdoor temperature once per outdoor unit, and fan speed and
> refrigerant temperature per indoor unit.

### Avoiding duplicate entities (Faikin's own HA discovery)

The Faikin firmware can publish its **own** Home Assistant discovery, which then
duplicates the add-on's entities (an English set under separate *Klima …*
devices next to the add-on's localized set). Do **not** turn Faikin's HA off to
stop this — the same firmware flag also stops the AC data the add-on reads, so
local mode would go blank.

Instead, on each Faikin module keep HA **enabled** but change its discovery
topic prefix (`topic.ha`) from `homeassistant` to a prefix Home Assistant does
not scan, e.g. **`homeassistant_disabled`**. The state feed keeps working and the
duplicate entities disappear. Then delete the leftover Faikin devices in Home
Assistant (their old retained configs persist until removed). Full walkthrough:
[docs/faikin-home-assistant.md](https://github.com/SukramJ/go-daikin2mqtt/blob/main/docs/faikin-home-assistant.md).

## Diagnostic reports

The web UI's **Diagnostics** section lists a report for every start, every
cloud poll that fails twice in a row (a dead authorization or a spent quota
at once), every Faikin module that drops off or loses its indoor unit, and
every refused command — with the debug log of exactly that operation,
whether or not debug logging is on, the rate-limit counters and a diagnosis
with what to try. "Open issue" opens the bug form prefilled and copies the
report; with it, the debug log and the device data are not needed. For a
unit with missing values, "Create device profile" and a learn recording go
into the *Device support* form. The client secret, the tokens and the
passwords are never in a report; the public variant hashes device IDs,
serial numbers, addresses, logins and names. The newest 20 reports per kind are kept
in `/data/diagreports`.
