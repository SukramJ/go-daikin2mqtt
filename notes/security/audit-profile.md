# Security audit profile

What a security audit of this bridge starts from. It is the input of the
owner's `security-audit` method, which several repositories share and which is
kept outside this one. The page describes structure, assumptions and decisions.
It never names an open finding. Report a vulnerability privately to the owner,
not in an issue.

go-daikin2mqtt bridges the Daikin ONECTA cloud, and optionally Faikin modules
on the LAN, to MQTT; it has a scheduler and a tools page.

## What is worth protecting

1. **The cloud tokens and the client secret.** The refresh token gives lasting
   access to the owner's Daikin account.
2. **Control of heating and cooling**, schedules included.
3. **Credentials** of the MQTT brokers and the web page.
4. **The cloud's daily request budget**; when it is used up, the bridge is blind.
5. **Availability.**

## Attackers

| Attacker | Has | In scope |
| --- | --- | --- |
| Device on the LAN | reaches the web page or the OAuth callback where they are bound to the network | yes, the reference attacker |
| Client on the MQTT broker | may publish below the topic root and, in local mode, the Faikin topics | yes, for what goes beyond the documented commands |
| Web page in the operator's browser | cross-site requests, DNS rebinding, framing, a forged login | yes |
| Reader of a published report | the public form | yes |
| Local user on the host | token and schedule files | yes for permissions |
| Other add-on or container on the host | the hassio network | yes |
| Daikin's cloud | the answers | crash and text only |
| Operator | configuration | no |

## Entry points

| Entry point | Default | Protection | Code |
| --- | --- | --- | --- |
| OAuth callback of the command line | on demand, loopback (`OAUTH_CALLBACK_BIND`) | state, PKCE | `Authorize` in `internal/daikin/auth/callback.go` |
| OAuth login and callback of the web page | with the page | password, Ingress or this computer as localhost; state, PKCE, go-bridgeui's checks | `linking` in `internal/web/access.go`, `handleAuthLogin`, `handleCallback` in `internal/web/` |
| Tools API: devices, patch, rate limit | with the page | go-bridgeui; `mutating` for writes | `internal/web/api.go` |
| Schedule API | with the page; 503 while `SCHEDULE_ENABLE` is off | the same | `internal/web/schedules.go`, `internal/schedule/` |
| Command topics | on | the broker's access control | `internal/coordinator/` |
| Faikin state topics | off (`LOCAL_MODE`) | the broker's access control | `internal/coordinator/local.go`, `internal/faikin/` |
| Maintenance topics | on (`MQTT_MAINTENANCE`) | the broker's access control | go-hamqtt `publisher` |
| Cloud answers | on | JSON decoding | `internal/daikin/client/client.go`, `internal/daikin/model/` |
| Web page: dashboard and reports | standalone off and bound to loopback; add-on on, Ingress only until a password is set | go-bridgeui: Basic auth, Host, peer and same-origin checks | `internal/web/web.go` |
| Configuration, environment, token and schedule files | on | validation, permissions | `internal/config/`, `internal/daikin/auth/store.go`, `internal/schedule/store.go` |

## Outbound connections

| To | Trust | Code |
| --- | --- | --- |
| Daikin's identity provider and API, fixed HTTPS addresses | system roots | `AuthorizeURL`, `TokenURL` in `internal/daikin/auth/oauth.go`; `DefaultBaseURL` in `internal/daikin/client/client.go` |
| MQTT broker, Faikin broker | plain by default; TLS verified unless `MQTT_TLS_INSECURE` | `internal/config/` |

## Expected from libraries

| Module | Expectation |
| --- | --- |
| go-bridgeui | no route answers without the password when one is set; a foreign page cannot trigger a write; no registered secret in a report |
| go-hamqtt, go-mqtt | retained commands are not executed; packet sizes are limited |

## Checks that already run

| Check | Covers | Does not cover |
| --- | --- | --- |
| gosec through golangci-lint, CodeQL (Go), Dependabot | data flow in Go, advisories | the page's scripts, shell scripts |
| Fuzz tests | none in this repository | command payloads, schedules, decoding |

## Accepted by decision

| Decision | Where it is recorded |
| --- | --- |
| Whoever may publish on the broker can use the commands and the maintenance topics | `config-template.yaml` |
| Without credentials the page is open to every permitted peer, writes included | go-bridgeui's audit profile |
| Linking the Daikin account is not part of that: it needs the password, Ingress or this computer as localhost | `internal/web/access.go` |
| Failed logins are not throttled, plain HTTP | go-bridgeui's audit profile |

## Slices

Topic letters are those of the method's catalogue: A authentication, C
browsers, D network position, E parsers, F injection, G files, H outbound
requests, I secrets, J concurrency, K supply chain, L MQTT bridges.

| # | Slice | Files | Topics | Last audit |
| --- | --- | --- | --- | --- |
| 1 | OAuth, tokens, cloud, web page | `internal/daikin/`, `internal/web/`, `internal/diag/`, `internal/config/`, `cmd/` | A, C, F, G, H, I | 2026-12-30, `370429b` |
| 2 | Commands, local mode, scheduler | `internal/coordinator/`, `internal/faikin/`, `internal/schedule/`, `internal/hass/`, `internal/layout/`, `internal/catalog/`, `internal/state/`, `internal/process/` | E, F, J, L | 2026-12-30, `370429b` |
| 3 | Delivery | `.github/`, `script/`, `addon/`, `Dockerfile`, `Makefile` | K | 2026-12-30, `370429b` |
