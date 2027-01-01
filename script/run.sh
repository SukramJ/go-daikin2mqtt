#!/usr/bin/with-contenv bashio
# SPDX-License-Identifier: MIT
# Copyright (C) 2026 The go-daikin2mqtt Authors.
# Home Assistant add-on entrypoint for go-daikin2mqtt.
#
# Reads the user's add-on options (/data/options.json) via bashio, maps them
# onto the daemon's DAIKIN_* environment variables, wires up Ingress and
# persistent token storage, and finally exec's the binary so it becomes
# PID 1 and receives signals directly.
set -e

bashio::log.info "Starting go-daikin2mqtt add-on..."

# --- Daikin / ONECTA cloud (OAuth2) ---
DAIKIN_CLIENT_ID="$(bashio::config 'client_id')"
export DAIKIN_CLIENT_ID
DAIKIN_CLIENT_SECRET="$(bashio::config 'client_secret')"
export DAIKIN_CLIENT_SECRET

# --- MQTT ---
# Zero-config: when mqtt_server is left empty, borrow the
# broker the Supervisor already knows about (the HA MQTT integration /
# core-mosquitto add-on) via the mqtt service. An explicit mqtt_server always
# wins.
# An assignment before its export, here and below: `export X="$(…)"` would hide
# that the Supervisor did not answer, and go on with an empty value.
# Until the service is offered the add-on waits.
if bashio::config.has_value 'mqtt_server'; then
  DAIKIN_MQTT_SERVER="$(bashio::config 'mqtt_server')"
  export DAIKIN_MQTT_SERVER
  DAIKIN_MQTT_PORT="$(bashio::config 'mqtt_port')"
  export DAIKIN_MQTT_PORT
  DAIKIN_MQTT_LOGIN="$(bashio::config 'mqtt_login')"
  export DAIKIN_MQTT_LOGIN
  DAIKIN_MQTT_PASSWORD="$(bashio::config 'mqtt_password')"
  export DAIKIN_MQTT_PASSWORD
  DAIKIN_MQTT_TLS="$(bashio::config 'mqtt_tls')"
  export DAIKIN_MQTT_TLS
  if bashio::config.true 'mqtt_tls' && [ "${DAIKIN_MQTT_PORT}" = "1883" ]; then
    bashio::log.warning "mqtt_tls is on but mqtt_port is 1883, the plaintext MQTT port; TLS brokers usually listen on 8883."
  fi
else
  # After a power cut this add-on can start before the broker's.
  waited=0
  until bashio::services.available 'mqtt'; do
    if [ $((waited % 60)) -eq 0 ]; then
      bashio::log.warning "mqtt_server is empty and Home Assistant offers no MQTT service yet; waiting for it. For a broker of your own set mqtt_server."
    fi
    waited=$((waited + 5))
    sleep 5
  done
  bashio::log.info "mqtt_server empty; using the Home Assistant MQTT service."
  DAIKIN_MQTT_SERVER="$(bashio::services 'mqtt' 'host')"
  export DAIKIN_MQTT_SERVER
  DAIKIN_MQTT_PORT="$(bashio::services 'mqtt' 'port')"
  export DAIKIN_MQTT_PORT
  DAIKIN_MQTT_LOGIN="$(bashio::services 'mqtt' 'username')"
  export DAIKIN_MQTT_LOGIN
  DAIKIN_MQTT_PASSWORD="$(bashio::services 'mqtt' 'password')"
  export DAIKIN_MQTT_PASSWORD
  # The service states whether its port speaks TLS; follow it, so the port
  # it hands over is never dialed with the wrong protocol.
  if [ "$(bashio::services 'mqtt' 'ssl')" = "true" ]; then
    export DAIKIN_MQTT_TLS="true"
  else
    export DAIKIN_MQTT_TLS="false"
  fi
fi
# CA bundle and the verification opt-out apply to whichever broker was chosen
# above. The daemon refuses the two together, warns when either is set while
# TLS is off, and stops when the CA file cannot be used.
if bashio::config.has_value 'mqtt_tls_ca'; then
  DAIKIN_MQTT_TLS_CA="$(bashio::config 'mqtt_tls_ca')"
  export DAIKIN_MQTT_TLS_CA
fi
DAIKIN_MQTT_TLS_INSECURE="$(bashio::config 'mqtt_tls_insecure')"
export DAIKIN_MQTT_TLS_INSECURE
DAIKIN_MQTT_TOPIC="$(bashio::config 'mqtt_topic')"
export DAIKIN_MQTT_TOPIC
# Client identifier. A broker disconnects the session it already holds when a
# second client presents the same id, so two instances against one broker must
# differ here. Empty is left unset so the daemon applies its own default, which
# is the string every installation presented before this option existed.
if bashio::config.has_value 'mqtt_client_id'; then
  DAIKIN_MQTT_CLIENT_ID="$(bashio::config 'mqtt_client_id')"
  export DAIKIN_MQTT_CLIENT_ID
fi
# mqtt-smarthome maintenance topics (loglevel, restart, stats). Unset options
# (an install saved before 0.14) leave the daemon's defaults: on, every 60 s.
if bashio::config.has_value 'mqtt_maintenance'; then
  DAIKIN_MQTT_MAINTENANCE="$(bashio::config 'mqtt_maintenance')"
  export DAIKIN_MQTT_MAINTENANCE
fi
if bashio::config.has_value 'mqtt_stats_interval'; then
  DAIKIN_MQTT_STATS_INTERVAL="$(bashio::config 'mqtt_stats_interval')"
  export DAIKIN_MQTT_STATS_INTERVAL
fi
# The Supervisor does not restart an add-on that exits cleanly, so the
# maintenance restart would simply stop it: refuse it (logged at warn). The
# daemon's own detection would read the container as supervised.
export DAIKIN_SUPERVISED="0"

# --- Home Assistant discovery ---
DAIKIN_HASS_ENABLE="$(bashio::config 'hass_enable')"
export DAIKIN_HASS_ENABLE

# --- Polling / rate limiting ---
DAIKIN_REFRESH_DAY_INTERVAL="$(bashio::config 'refresh_day_interval')"
export DAIKIN_REFRESH_DAY_INTERVAL
DAIKIN_REFRESH_NIGHT_INTERVAL="$(bashio::config 'refresh_night_interval')"
export DAIKIN_REFRESH_NIGHT_INTERVAL

# --- Misc ---
DAIKIN_LANGUAGE="$(bashio::config 'language')"
export DAIKIN_LANGUAGE

# --- Diagnostic web UI / Ingress ---
# Bind to all interfaces on 8080 so the Supervisor's Ingress proxy can reach
# the UI (the daemon's 127.0.0.1 default is unreachable from the proxy).
DAIKIN_WEB_ENABLE="$(bashio::config 'web_enable')"
export DAIKIN_WEB_ENABLE
export DAIKIN_WEB_BIND="0.0.0.0:8080"
# The Supervisor's Ingress proxy connects from this address and has signed its
# user in, whatever name Home Assistant is opened by.
export DAIKIN_WEB_TRUSTED_PROXIES="172.30.32.2/32"
if bashio::config.has_value 'web_user'; then
  DAIKIN_WEB_USER="$(bashio::config 'web_user')"
  export DAIKIN_WEB_USER
fi
# Without a password only Ingress is served, also on a mapped port. The daemon
# refuses a user without a password and a password without a user.
if bashio::config.has_value 'web_password'; then
  DAIKIN_WEB_PASSWORD="$(bashio::config 'web_password')"
  export DAIKIN_WEB_PASSWORD
else
  export DAIKIN_WEB_ALLOWED_PEERS="172.30.32.2/32"
  bashio::log.info "No web_password set: the web UI is served through Ingress only."
fi

# The OAuth2 callback is served by the same web UI/port behind Ingress.
export DAIKIN_OAUTH_CALLBACK_BIND="0.0.0.0:8080"

# Redirect URI: Daikin requires an HTTPS, portal-registered URI. When this is
# left empty the daemon derives it automatically from the incoming request —
# behind Ingress that yields the add-on's external HTTPS ingress URL
# (…/callback), logged at login time so you can register it with the portal.
# Set an explicit value only to override (e.g. a dedicated reverse-proxy or
# tunnel URL). Leaving DAIKIN_REDIRECT_URI unset enables the auto-derivation.
if bashio::config.has_value 'redirect_uri'; then
  DAIKIN_REDIRECT_URI="$(bashio::config 'redirect_uri')"
  export DAIKIN_REDIRECT_URI
fi

# --- Local-first control (Faikin / Faikout) ---
DAIKIN_LOCAL_MODE="$(bashio::config 'local_mode')"
export DAIKIN_LOCAL_MODE
if bashio::config.true 'local_mode'; then
  # local_faikin_port is documented as used only with local_faikin_server.
  # Under TLS that has to hold: an exported 1883 would make the daemon open a
  # second, plaintext connection to the main broker's host (with the main
  # credentials) instead of sharing the TLS one — unset, the daemon lets the
  # Faikin port follow MQTT_PORT. Without TLS it is exported as before, so
  # existing plaintext setups behave exactly as they did.
  if bashio::config.has_value 'local_faikin_server' || [ "${DAIKIN_MQTT_TLS}" != "true" ]; then
    DAIKIN_LOCAL_FAIKIN_PORT="$(bashio::config 'local_faikin_port')"
    export DAIKIN_LOCAL_FAIKIN_PORT
  fi
  if bashio::config.has_value 'local_faikin_server'; then
    DAIKIN_LOCAL_FAIKIN_SERVER="$(bashio::config 'local_faikin_server')"
    export DAIKIN_LOCAL_FAIKIN_SERVER
  fi
  if bashio::config.has_value 'local_faikin_login'; then
    DAIKIN_LOCAL_FAIKIN_LOGIN="$(bashio::config 'local_faikin_login')"
    export DAIKIN_LOCAL_FAIKIN_LOGIN
  fi
  if bashio::config.has_value 'local_faikin_password'; then
    DAIKIN_LOCAL_FAIKIN_PASSWORD="$(bashio::config 'local_faikin_password')"
    export DAIKIN_LOCAL_FAIKIN_PASSWORD
  fi
  if bashio::config.has_value 'local_faikin_prefix'; then
    DAIKIN_LOCAL_FAIKIN_PREFIX="$(bashio::config 'local_faikin_prefix')"
    export DAIKIN_LOCAL_FAIKIN_PREFIX
  fi
  # Join the "id=host" option list into the scalar "id=host,id=host" the daemon
  # parses (a map cannot ride a single env var).
  device_map="$(jq -r '.local_device_map // [] | join(",")' /data/options.json)"
  if [ -n "${device_map}" ]; then
    export DAIKIN_LOCAL_DEVICE_MAP="${device_map}"
  fi
  bashio::log.info "Local-first mode on; Faikin broker: ${DAIKIN_LOCAL_FAIKIN_SERVER:-<same as MQTT>}"
fi

# --- Multi-split outdoor-unit constraints ---
DAIKIN_MULTISPLIT_MODE_SYNC="$(bashio::config 'multisplit_mode_sync')"
export DAIKIN_MULTISPLIT_MODE_SYNC
DAIKIN_MULTISPLIT_OUTDOOR_AGGREGATE="$(bashio::config 'multisplit_outdoor_aggregate')"
export DAIKIN_MULTISPLIT_OUTDOOR_AGGREGATE
DAIKIN_ENFORCE_MUTUAL_EXCLUSIVE="$(bashio::config 'enforce_mutual_exclusive')"
export DAIKIN_ENFORCE_MUTUAL_EXCLUSIVE

# --- Weekly schedules ---
DAIKIN_SCHEDULE_ENABLE="$(bashio::config 'schedule_enable')"
export DAIKIN_SCHEDULE_ENABLE
if bashio::config.true 'schedule_enable'; then
  DAIKIN_SCHEDULE_CATCHUP="$(bashio::config 'schedule_catchup')"
  export DAIKIN_SCHEDULE_CATCHUP
  # Empty means "the daemon's own zone", which under Home Assistant is the
  # Supervisor's TZ — usually what the operator expects.
  if bashio::config.has_value 'schedule_timezone'; then
    DAIKIN_SCHEDULE_TIMEZONE="$(bashio::config 'schedule_timezone')"
    export DAIKIN_SCHEDULE_TIMEZONE
  fi
  bashio::log.info "Weekly schedules on; timezone: ${DAIKIN_SCHEDULE_TIMEZONE:-<system>}"
fi

# --- Persistent state ---
# Store the rotated refresh token on the add-on's /data volume so it
# survives add-on restarts and updates.
export DAIKIN_TOKEN_STORE_PATH="/data/token-store.json"
# The diagnostic reports (web UI → Diagnostics) live on the same volume.
export DAIKIN_DATA_DIR="/data"
# Same for the schedules, so they survive add-on updates.
export DAIKIN_SCHEDULE_STORE_PATH="/data/schedules.json"

bashio::log.info "Configuration prepared; MQTT server: ${DAIKIN_MQTT_SERVER}:${DAIKIN_MQTT_PORT} (tls=${DAIKIN_MQTT_TLS})"
bashio::log.info "Web UI / OAuth callback bound to ${DAIKIN_WEB_BIND}."

# Hand off to the daemon (becomes PID 1).
exec /usr/bin/daikin2mqtt
