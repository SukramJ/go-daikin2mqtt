#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (C) 2026 The go-daikin2mqtt Authors.
#
# go-daikin2mqtt — Linux installer.
#
# Downloads a release tarball from GitHub, verifies its SHA-256
# checksum, installs the binaries under /opt/go-daikin2mqtt, creates a
# dedicated `daikin` system user, runs an interactive wizard for the
# config fields that have no usable default, and registers a hardened
# systemd service.
#
# Designed for the curl|bash idiom:
#
#   curl -sSfL https://raw.githubusercontent.com/SukramJ/go-daikin2mqtt/main/script/install.sh | sudo bash
#
# Pin a specific version:
#
#   curl -sSfL https://raw.githubusercontent.com/SukramJ/go-daikin2mqtt/main/script/install.sh | sudo bash -s -- 1.2.3
#
# The wizard prompts read from /dev/tty so they work even when the
# script itself is being piped through stdin.

set -euo pipefail

# --- knobs ------------------------------------------------------------------

REPO="${REPO:-SukramJ/go-daikin2mqtt}"
PREFIX="${PREFIX:-/opt/go-daikin2mqtt}"
CONFIG_DIR="${CONFIG_DIR:-/etc/go-daikin2mqtt}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.yaml}"
BIN_LINK_DIR="${BIN_LINK_DIR:-/usr/local/bin}"
SERVICE_USER="${SERVICE_USER:-daikin}"
SERVICE_GROUP="${SERVICE_GROUP:-daikin}"
SERVICE_NAME="${SERVICE_NAME:-go-daikin2mqtt}"
SYSTEMD_UNIT="/etc/systemd/system/${SERVICE_NAME}.service"
# What the daemon writes: the rotated OAuth token, the schedules and the
# diagnostic reports. systemd creates this directory for the service user.
STATE_DIR="/var/lib/${SERVICE_NAME}"

VERSION="${1:-}"
ASSUME_YES="${ASSUME_YES:-0}"

# --- ansi helpers -----------------------------------------------------------

if [ -t 1 ]; then
	BOLD=$(printf '\033[1m'); DIM=$(printf '\033[2m')
	RED=$(printf '\033[31m'); GREEN=$(printf '\033[32m')
	YELLOW=$(printf '\033[33m'); CYAN=$(printf '\033[36m'); RESET=$(printf '\033[0m')
else
	BOLD=""; DIM=""; RED=""; GREEN=""; YELLOW=""; CYAN=""; RESET=""
fi

info()  { printf '%s==>%s %s\n'      "${CYAN}${BOLD}" "${RESET}" "$*"; }
ok()    { printf '%s  ✓%s %s\n'      "${GREEN}"     "${RESET}" "$*"; }
warn()  { printf '%s  ! %s%s\n'      "${YELLOW}"    "$*" "${RESET}" >&2; }
die()   { printf '%s  ✗ %s%s\n'      "${RED}${BOLD}" "$*" "${RESET}" >&2; exit 1; }

# --- interactive prompts ----------------------------------------------------

# read-from-tty so curl|bash still gets keystrokes; falls back to stdin
# when no tty is attached (CI dry-runs).
TTY=/dev/tty
[ -r "$TTY" ] || TTY=/dev/stdin

# The answer goes to stdout, so the question never may: without a terminal it
# goes to stderr.
prompt() {
	local question="$1" default="${2:-}" answer
	if [ -n "$default" ]; then
		printf '%s%s%s [%s]: ' "${BOLD}" "$question" "${RESET}" "$default" > /dev/tty 2>/dev/null \
			|| printf '%s [%s]: ' "$question" "$default" >&2
	else
		printf '%s%s%s: ' "${BOLD}" "$question" "${RESET}" > /dev/tty 2>/dev/null \
			|| printf '%s: ' "$question" >&2
	fi
	IFS= read -r answer <"$TTY" || answer=""
	[ -n "$answer" ] || answer="$default"
	printf '%s' "$answer"
}

prompt_yn() {
	local question="$1" default="${2:-n}" answer
	local hint="[y/N]"; [ "$default" = "y" ] && hint="[Y/n]"
	answer="$(prompt "$question $hint" "$default")"
	case "$answer" in
		[yY]|[yY][eE][sS]) return 0 ;;
		*) return 1 ;;
	esac
}

# --- release download --------------------------------------------------------
#
# A release tag starts with a 'v' (v0.21.0), the names of its files carry the
# version without it (go-daikin2mqtt-0.21.0-linux-amd64.tar.gz). TAG belongs in
# the address, VERSION in the file names.

resolve_latest_tag() {
	# Use the unauthenticated GitHub API. 60 req/hour/IP is plenty for
	# a one-shot installer; the rate limit only matters if a user is
	# spamming the script.
	local url="https://api.github.com/repos/${REPO}/releases/latest"
	local tag
	tag=$(curl -sSfL "$url" | awk -F'"' '/"tag_name":/ && !seen {print $4; seen = 1}')
	[ -n "$tag" ] || die "could not resolve latest release from $url"
	printf '%s' "$tag"
}

# fetch_release_assets TAG ARCHIVE DIR downloads the archive and the checksum
# list of a release into DIR.
fetch_release_assets() {
	local base="https://github.com/${REPO}/releases/download/$1" file
	for file in "$2" SHA256SUMS; do
		curl -sSfL --retry 3 -o "$3/${file}" "${base}/${file}" \
			|| die "download failed: ${base}/${file}"
	done
}

# --- config file ------------------------------------------------------------

# yaml_string VALUE prints VALUE as a double-quoted YAML scalar.
yaml_string() {
	printf '"%s"' "$(printf '%s' "$1" | sed 's/[\\"]/\\&/g')"
}

# ask_config sets the variables render_config puts into the template. An
# answer may stay empty: the daemon then starts and waits for its
# configuration, so the wizard only says what is missing.
ask_config() {
	CLIENT_ID="$(prompt 'Daikin ONECTA client ID')"
	CLIENT_SECRET="$(prompt 'Daikin ONECTA client secret')"
	if [ -z "$CLIENT_ID" ] || [ -z "$CLIENT_SECRET" ]; then
		warn "set CLIENT_ID and CLIENT_SECRET in ${CONFIG_FILE}; the bridge waits for them"
	fi
	MQTT_SERVER="$(prompt 'MQTT broker host' 'localhost')"
	if prompt_yn 'Enable Home Assistant auto-discovery?' y; then
		HASS_ENABLE=true
	else
		HASS_ENABLE=false
	fi
}

# render_config TEMPLATE prints the template with the answers of ask_config in
# it. The values travel in the environment, because awk -v would interpret
# backslashes in them.
render_config() {
	ANSWER_ID="$(yaml_string "$CLIENT_ID")" \
	ANSWER_SECRET="$(yaml_string "$CLIENT_SECRET")" \
	ANSWER_MQTT="$(yaml_string "$MQTT_SERVER")" \
	ANSWER_HASS="$HASS_ENABLE" \
	awk '
		/^CLIENT_ID:/     { print "CLIENT_ID: "     ENVIRON["ANSWER_ID"]; next }
		/^CLIENT_SECRET:/ { print "CLIENT_SECRET: " ENVIRON["ANSWER_SECRET"]; next }
		/^MQTT_SERVER:/   { print "MQTT_SERVER: "   ENVIRON["ANSWER_MQTT"]; next }
		/^HASS_ENABLE:/   { print "HASS_ENABLE: "   ENVIRON["ANSWER_HASS"]; next }
		{ print }
	' "$1"
}

# config_value KEY FILE prints the value of a one-line key without its quotes.
config_value() {
	sed -n "s/^$1:[[:space:]]*//p" "$2" | sed "s/[[:space:]]#.*//; s/[[:space:]]*\$//; s/^[\"']//; s/[\"']\$//"
}

# --- state -------------------------------------------------------------------

# keep_state OLD NEW copies the token and the schedules of an installation
# whose service user was given a home directory, so that the move to STATE_DIR
# costs neither. A file that is in NEW already wins. The service user does the
# copying: both directories are its own, and root must not follow a link there.
# The service is stopped for it, because it may be renewing the token. A copy
# that fails ends the installation: the new version would start without a login.
keep_state() {
	local file
	for file in token-store.json schedules.json; do
		if [ ! -f "$1/${file}" ] || [ -e "$2/${file}" ]; then
			continue
		fi
		systemctl stop "${SERVICE_NAME}" 2>/dev/null || true
		install -d -m 0700 -o "$SERVICE_USER" -g "$SERVICE_GROUP" "$STATE_DIR"
		if runuser -u "$SERVICE_USER" -- \
			sh -c 'umask 077 && mkdir -p "$2" && cp "$1/$3" "$2/$3.new" && mv "$2/$3.new" "$2/$3"' sh "$1" "$2" "$file"; then
			ok "copied ${file} from $1 to $2"
		else
			die "could not copy ${file} from $1 to $2"
		fi
	done
}

# check_store_paths names a file the configuration puts where the daemon may
# not write. It replaces its files by renaming, so it needs the directory.
check_store_paths() {
	local key path dir
	for key in TOKEN_STORE_PATH SCHEDULE_STORE_PATH; do
		path="$(config_value "$key" "$CONFIG_FILE")"
		[ -n "$path" ] || continue
		dir="$(dirname "$path")"
		if ! runuser -u "$SERVICE_USER" -- test -w "$dir"; then
			warn "${key} is ${path}, but ${SERVICE_USER} may not write to ${dir}: move the file to ${STATE_DIR}/daikin2mqtt and empty the key"
		fi
	done
}

# --- systemd unit ------------------------------------------------------------

# render_unit prints the unit. It names the catalog's full path, because
# systemd starts a service in the root directory. The user has no home
# directory, and ProtectHome would hide it, so the XDG variables point the
# daemon's default paths at the state directory; a path set in the
# configuration still wins.
render_unit() {
	cat <<EOF
# Generated by go-daikin2mqtt install.sh ${VERSION}
# Re-running the installer rewrites this file; keep changes of your own in a
# drop-in (systemctl edit ${SERVICE_NAME}).

[Unit]
Description=Daikin ONECTA cloud MQTT bridge (${SERVICE_NAME})
Documentation=https://github.com/${REPO}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_GROUP}
ExecStart=${PREFIX}/daikin2mqtt --config ${CONFIG_FILE} --catalog ${PREFIX}/characteristics.yaml
StateDirectory=${SERVICE_NAME}
StateDirectoryMode=0700
Environment=XDG_CONFIG_HOME=${STATE_DIR}
Environment=XDG_STATE_HOME=${STATE_DIR}
# The restart command over MQTT ends the daemon cleanly. Restart=always starts
# it again after that too, and DAIKIN_SUPERVISED tells the daemon so.
Environment=DAIKIN_SUPERVISED=1
Restart=always
RestartSec=5
TimeoutStopSec=30

# Hardening — the daemon only needs outbound TCP to the ONECTA cloud +
# broker, so everything else is closed off.
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
ProtectClock=yes
LockPersonality=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
SystemCallArchitectures=native
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
CapabilityBoundingSet=
AmbientCapabilities=

# For a TOKEN_STORE_PATH or SCHEDULE_STORE_PATH in the config directory. The
# rights of the directory and of config.yaml still apply.
ReadWritePaths=${CONFIG_DIR}

[Install]
WantedBy=multi-user.target
EOF
}

# --- update -----------------------------------------------------------------
#
# The new release is laid out completely beside the running one, then put in
# its place with a rename. Nothing of the running one is touched before that:
# a full disk or a lost connection ends the run with the old version still
# installed and running.

BACKUP=""        # where the version before this run is kept, once it is
SWAPPED=0        # 1 from the first rename until the new version is running
WAS_ACTIVE=0     # 1 when the service ran before this run
HAD_UNIT=0       # 1 when a unit was there before this run

# stage_release STAGE lays the release out in ${PREFIX}.new, and the unit
# beside the one in use.
stage_release() {
	local stage="$1" file
	rm -rf "${PREFIX}.new"
	install -d -m 0755 -o root -g root "${PREFIX}.new"
	for file in daikin2mqtt daikin2mqtt-util; do
		install -m 0755 -o root -g root "${stage}/${file}" "${PREFIX}.new/${file}"
	done
	for file in characteristics.yaml config-template.yaml README.md LICENSE changelog.md; do
		install -m 0644 -o root -g root "${stage}/${file}" "${PREFIX}.new/${file}"
	done
	# An older VERSION may have an archive with fewer files.
	for file in THIRD-PARTY-NOTICES.md; do
		if [ -f "${stage}/${file}" ]; then
			install -m 0644 -o root -g root "${stage}/${file}" "${PREFIX}.new/${file}"
		fi
	done
	# What keep_list compares with at the next update.
	install -m 0644 -o root -g root "${stage}/characteristics.yaml" "${PREFIX}.new/characteristics.yaml.orig"
	render_unit > "${SYSTEMD_UNIT}.new"
	chmod 0644 "${SYSTEMD_UNIT}.new"
	# On the disk before anything points at it.
	sync
}

# keep_list saves a characteristics.yaml the user changed, for good: the new version
# uses its own, and the backup it would be in is removed after the next update.
# An installation from before characteristics.yaml.orig cannot tell, so a list other than
# the new one is saved once.
keep_list() {
	local used="${PREFIX}/characteristics.yaml" orig="${PREFIX}/characteristics.yaml.orig" kept copy
	[ -f "$used" ] || return 0
	[ -f "$orig" ] || orig="${PREFIX}.new/characteristics.yaml"
	if cmp -s "$used" "$orig"; then
		return 0
	fi
	for copy in "${CONFIG_DIR}"/characteristics.kept.*.yaml; do
		if cmp -s "$used" "$copy"; then
			return 0
		fi
	done
	kept="${CONFIG_DIR}/characteristics.kept.$(date -u +%Y%m%d%H%M%S).yaml"
	install -d -m 0755 -o root -g root "$CONFIG_DIR"
	install -m 0644 -o root -g root "$used" "${kept}.new"
	mv "${kept}.new" "$kept"
	warn "your characteristics.yaml is not the one this version brings; the new one is used now"
	warn "yours is kept as ${kept}: carry your changes over to ${PREFIX}/characteristics.yaml"
}

# swap_release puts what stage_release laid out in place.
swap_release() {
	if systemctl is-active --quiet "${SERVICE_NAME}"; then
		WAS_ACTIVE=1
	fi
	if [ -f "$SYSTEMD_UNIT" ]; then
		cp -p "$SYSTEMD_UNIT" "${SYSTEMD_UNIT}.bak"
		HAD_UNIT=1
	fi
	SWAPPED=1
	if [ -d "$PREFIX" ]; then
		local backup
		backup="${PREFIX}.bak.$(date -u +%Y%m%d%H%M%S)"
		mv "$PREFIX" "$backup"
		BACKUP="$backup"
	fi
	mv "${PREFIX}.new" "$PREFIX"
	mv "${SYSTEMD_UNIT}.new" "$SYSTEMD_UNIT"
}

# start_service starts the installed version and watches it for a few
# seconds. A daemon that ends is started again by systemd only after
# RestartSec, so it shows as not active in between.
start_service() {
	systemctl daemon-reload
	systemctl enable "${SERVICE_NAME}" >/dev/null
	systemctl restart "${SERVICE_NAME}"
	local i
	for i in 1 2 3 4; do
		sleep 1
		systemctl is-active --quiet "${SERVICE_NAME}" || return 1
	done
}

# roll_back puts the version before this run back and starts it again.
roll_back() {
	SWAPPED=0
	if [ -z "$BACKUP" ]; then
		# The first installation, or nothing was moved yet.
		return 0
	fi
	warn "putting the version before this run back"
	rm -rf "$PREFIX"
	mv "$BACKUP" "$PREFIX"
	if [ "$HAD_UNIT" = 1 ]; then
		cp -p "${SYSTEMD_UNIT}.bak" "$SYSTEMD_UNIT"
	fi
	systemctl daemon-reload || true
	if [ "$WAS_ACTIVE" = 1 ]; then
		systemctl restart "${SERVICE_NAME}" || true
	else
		systemctl stop "${SERVICE_NAME}" || true
	fi
	warn "the previous version is installed again; ${CONFIG_FILE} was not changed"
}

# prune_backups removes the backups of earlier runs, known by their time
# stamp, and keeps the one this run made.
prune_backups() {
	[ -n "$BACKUP" ] || return 0
	local dir stamp
	for dir in "${PREFIX}".bak.*; do
		stamp="${dir#"${PREFIX}".bak.}"
		case "$stamp" in
			*[!0-9]*) continue ;;
		esac
		if [ "${#stamp}" -eq 14 ] && [ -d "$dir" ] && [ "$dir" != "$BACKUP" ]; then
			rm -rf "$dir"
		fi
	done
}

# on_exit runs however the script ends.
on_exit() {
	local status=$?
	trap - EXIT
	set +e
	if [ "$status" -ne 0 ] && [ "$SWAPPED" = 1 ]; then
		roll_back
	fi
	rm -rf "${PREFIX}.new" "${SYSTEMD_UNIT}.new" "${WORK:-}"
	exit "$status"
}

# install_release STAGE installs the release and starts it, or leaves the
# version before it in place.
install_release() {
	info "installing to ${PREFIX}"
	stage_release "$1"
	keep_list
	swap_release
	ok "binaries, assets and unit installed"
	keep_state "$(getent passwd "$SERVICE_USER" | cut -d: -f6)/.config/daikin2mqtt" "${STATE_DIR}/daikin2mqtt"
	info "starting ${SERVICE_NAME}"
	if ! start_service; then
		warn "${SERVICE_NAME} did not stay up — see: journalctl -u ${SERVICE_NAME} -n 50"
		systemctl status --no-pager "${SERVICE_NAME}" || true
		exit 1
	fi
	SWAPPED=0
	ok "${SERVICE_NAME} is running"
	if [ -n "$BACKUP" ]; then
		prune_backups
		ok "the version before is kept in ${BACKUP}"
	fi
}

# Sourced, as the test does, the file only defines its functions. In
# "curl … | bash" BASH_SOURCE is empty, and the installation runs.
if [ "${BASH_SOURCE[0]:-$0}" != "$0" ]; then
	return 0
fi

# --- preconditions ----------------------------------------------------------

[ "$(id -u)" -eq 0 ] || die "run as root (use sudo)"
[ "$(uname -s)" = "Linux" ] || die "this installer only supports Linux"
command -v systemctl >/dev/null || die "systemctl not found — this installer requires systemd"

for tool in curl tar awk sha256sum install useradd runuser getent; do
	command -v "$tool" >/dev/null || die "required tool missing: $tool"
done

# Architecture mapping — only ship the targets we cross-compile in the
# release pipeline. Bail out on anything else with a clear message so
# the user knows to build from source.
case "$(uname -m)" in
	x86_64|amd64) ARCH=amd64 ;;
	aarch64|arm64) ARCH=arm64 ;;
	*) die "unsupported architecture: $(uname -m) (need x86_64 or aarch64)" ;;
esac

# --- version -----------------------------------------------------------------

if [ -z "$VERSION" ]; then
	info "resolving latest release from github.com/${REPO}"
	TAG="$(resolve_latest_tag)"
	VERSION="${TAG#v}"
	ok "latest is ${BOLD}${VERSION}${RESET}"
else
	VERSION="${VERSION#v}"
	TAG="v${VERSION}"
	ok "installing requested version ${BOLD}${VERSION}${RESET}"
fi

ARCHIVE="go-daikin2mqtt-${VERSION}-linux-${ARCH}.tar.gz"

# --- download + verify ------------------------------------------------------

WORK="$(mktemp -d -t go-daikin2mqtt-install.XXXXXX)"
trap on_exit EXIT
trap 'exit 1' INT TERM HUP

info "downloading ${ARCHIVE}"
fetch_release_assets "$TAG" "$ARCHIVE" "$WORK"

info "verifying SHA-256"
(
	cd "$WORK"
	# Only verify our specific archive — SHA256SUMS lists every arch.
	grep " ${ARCHIVE}\$" SHA256SUMS \
		| sha256sum --check --strict --status \
		|| { echo "checksum mismatch for ${ARCHIVE}" >&2; exit 1; }
)
ok "checksum OK"

info "extracting"
tar -xzf "${WORK}/${ARCHIVE}" -C "$WORK"
STAGE="${WORK}/go-daikin2mqtt-${VERSION}-linux-${ARCH}"
[ -x "${STAGE}/daikin2mqtt" ] || die "extracted tree is missing daikin2mqtt binary"

# --- service user -----------------------------------------------------------

if id -u "$SERVICE_USER" >/dev/null 2>&1; then
	ok "service user '${SERVICE_USER}' already exists"
else
	info "creating system user '${SERVICE_USER}'"
	useradd --system --no-create-home --shell /usr/sbin/nologin \
		--user-group --comment "go-daikin2mqtt daemon" "$SERVICE_USER"
	ok "user '${SERVICE_USER}' created"
fi

# --- config wizard ----------------------------------------------------------

install -d -m 0755 -o root -g root "$CONFIG_DIR"

if [ -f "$CONFIG_FILE" ]; then
	ok "config already present at ${CONFIG_FILE} — leaving it untouched"
else
	info "no config at ${CONFIG_FILE} — running first-time wizard"
	printf '\n%s%sFill in the fields that have no sensible default.%s\n' \
		"${DIM}" "" "${RESET}" > /dev/tty 2>/dev/null || true
	printf '%s%sEverything else is taken from the template and can be edited later.%s\n\n' \
		"${DIM}" "" "${RESET}" > /dev/tty 2>/dev/null || true

	ask_config
	# Under its name only once it is complete: the next run takes whatever
	# is there as the user's own file.
	render_config "${STAGE}/config-template.yaml" > "${WORK}/config.yaml"
	install -m 0640 -o root -g "$SERVICE_GROUP" "${WORK}/config.yaml" "${CONFIG_FILE}.new"
	mv "${CONFIG_FILE}.new" "$CONFIG_FILE"
	ok "wrote ${CONFIG_FILE} (mode 0640, group ${SERVICE_GROUP})"
fi

# --- install + start --------------------------------------------------------

check_store_paths
install_release "$STAGE"

# Symlinks for PATH convenience — daikin2mqtt-util in particular is more
# useful when it's just a `daikin2mqtt-util` away.
ln -sf "${PREFIX}/daikin2mqtt"      "${BIN_LINK_DIR}/daikin2mqtt"
ln -sf "${PREFIX}/daikin2mqtt-util" "${BIN_LINK_DIR}/daikin2mqtt-util"
ok "symlinks in ${BIN_LINK_DIR}"

# --- done -------------------------------------------------------------------

cat <<EOF

${GREEN}${BOLD}install complete${RESET} — go-daikin2mqtt ${VERSION} (linux/${ARCH})

  binaries     ${PREFIX}/{daikin2mqtt,daikin2mqtt-util}
  symlinks     ${BIN_LINK_DIR}/{daikin2mqtt,daikin2mqtt-util}
  config       ${CONFIG_FILE}
  state        ${STATE_DIR}
  unit         ${SYSTEMD_UNIT}
  service user ${SERVICE_USER}

useful commands:
  systemctl status   ${SERVICE_NAME}
  journalctl -u      ${SERVICE_NAME} -f
  sudo -u ${SERVICE_USER} env XDG_CONFIG_HOME=${STATE_DIR} \\
    daikin2mqtt-util auth --config ${CONFIG_FILE}   # connect to Daikin
  sudo nano ${CONFIG_FILE}                      # edit MQTT credentials, intervals, …
  sudo systemctl restart ${SERVICE_NAME}        # after editing config
EOF
