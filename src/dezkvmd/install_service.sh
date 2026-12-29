#!/usr/bin/env bash
#
# install_service.sh
#
# Installs dezkvmd:
#   1. Builds it from this folder
#   2. Sets up hardware video encoding for the WebRTC streaming mode, when the
#      board supports it (asks first):
#        - Rockchip SoCs: builds ffmpeg-rockchip
#          (platforms/rockchip/install_ffmpeg_rkmpp.sh)
#        - Allwinner H616/H618/H3: builds and loads an experimental kernel driver
#          (platforms/allwinner/cedrus-h264-enc/install_driver.sh)
#        - Intel CPUs: installs the VA-API drivers for Quick Sync
#   3. Installs it as two systemd services that run from this folder:
#        - dezkvmd: the page and everything else, as the user "dezkvm", which
#          may use the capture cards and serial ports but nothing more
#        - dezkvmd-helper: mounts and formats the USB drives of the port units
#          and restarts the host, as root. It only listens to dezkvmd.
#
# Run it again to update after a "git pull", or after moving the folder.
# uninstall_service.sh removes everything again.
#
# Usage:
#   sudo ./install_service.sh [options]
#
# Options:
#   -y, --yes          Answer yes to every question (unattended install)
#   --no-build         Use the existing ./dezkvmd instead of building it
#   --no-encoder       Skip the hardware encoder setup
#   --no-start         Install and enable the service but do not start it now
#   --dry-run          Show what would be done without changing anything
#   -h, --help         Show this help
#
set -euo pipefail

SERVICE_NAME=dezkvmd
UNIT_FILE=/etc/systemd/system/${SERVICE_NAME}.service
HELPER_NAME=dezkvmd-helper
HELPER_FILE=/etc/systemd/system/${HELPER_NAME}.service
UDEV_FILE=/etc/udev/rules.d/60-dezkvm.rules
APP_USER=dezkvm # the same name is in mod/roothelper
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
RKMPP_SCRIPT="${SCRIPT_DIR}/platforms/rockchip/install_ffmpeg_rkmpp.sh"
RKMPP_FFMPEG=/opt/ffmpeg-rkmpp/bin/ffmpeg
CEDRUS_SCRIPT="${SCRIPT_DIR}/platforms/allwinner/cedrus-h264-enc/install_driver.sh"

ASSUME_YES=0
NO_BUILD=0
SKIP_ENCODER=0
NO_START=0
DRY_RUN=0

log()  { printf '\033[1;32m[dezkvmd]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[dezkvmd] warning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[dezkvmd] error:\033[0m %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed -e '/^set -euo/d' -e 's/^# \{0,1\}//'; exit 0; }

# run prints the command in dry-run mode instead of executing it
run() {
    if [[ $DRY_RUN -eq 1 ]]; then
        printf '  would run: %s\n' "$*"
    else
        "$@"
    fi
}

have_tty() { [[ -r /dev/tty ]] && { true </dev/tty; } 2>/dev/null; }

# ask "question" default(y|n) -> returns 0 for yes. Reads from the terminal so
# it also works when the script is piped; without a terminal the default wins.
ask() {
    local question=$1 default=$2 reply hint
    if [[ $ASSUME_YES -eq 1 ]]; then
        return 0
    fi
    [[ $default == y ]] && hint='[Y/n]' || hint='[y/N]'
    if have_tty; then
        read -r -p "$question $hint " reply </dev/tty || reply=''
    else
        reply=''
    fi
    reply=${reply:-$default}
    [[ $reply =~ ^[Yy] ]]
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        -y|--yes)     ASSUME_YES=1; shift ;;
        --no-build)   NO_BUILD=1; shift ;;
        --no-encoder) SKIP_ENCODER=1; shift ;;
        --no-start)   NO_START=1; shift ;;
        --dry-run)    DRY_RUN=1; shift ;;
        -h|--help)    usage ;;
        *)            die "unknown option: $1 (see --help)" ;;
    esac
done

# ---------------------------------------------------------------- checks

if [[ $DRY_RUN -eq 0 && $EUID -ne 0 ]]; then
    die "run this script as root: sudo $0 $*"
fi
command -v systemctl >/dev/null || die "systemctl not found, this system does not use systemd"
[[ $SCRIPT_DIR != *$'\n'* ]] || die "the install path contains a newline, move the folder first"
[[ -d "$SCRIPT_DIR/www" ]] || die "$SCRIPT_DIR does not look like the dezkvmd folder (no www/ next to this script)"

log "Installing the ${SERVICE_NAME} service from ${SCRIPT_DIR}"

# ----------------------------------------------------------------- build

# dezkvmd reads ./config relative to its working directory, so the binary
# must live in (and run from) this folder.
BINARY="${SCRIPT_DIR}/dezkvmd"

# Run make and git as the folder's owner: build files should not be owned by
# root, and git refuses to work in a folder of somebody else
OWNER=$(stat -c %U "$SCRIPT_DIR")
id "$OWNER" >/dev/null 2>&1 || OWNER=root
AS_OWNER=()
if [[ $EUID -eq 0 && $OWNER != root ]] && command -v sudo >/dev/null; then
    AS_OWNER=(sudo -u "$OWNER" -H)
fi

# find_go prints the path of go. sudo resets PATH, so the default location of
# the go.dev package has to be checked too.
find_go() {
    command -v go && return
    [[ -x /usr/local/go/bin/go ]] && echo /usr/local/go/bin/go
}

install_packages() {
    local missing
    command -v apt-get >/dev/null || return 0
    missing=$("${SCRIPT_DIR}/install_dependencies.sh" --check 2>/dev/null | sed -n 's/^Missing packages: //p' || true)
    [[ -n $missing ]] || return 0
    if ask "Install the packages dezkvmd needs (${missing})?" y; then
        run "${SCRIPT_DIR}/install_dependencies.sh"
    else
        warn "continuing without: ${missing}"
    fi
}

build_dezkvmd() {
    local go=$1 minor jobs cores
    # Go 1.21 and later download the version go.mod asks for by themselves
    minor=$(cd / && GOTOOLCHAIN=local "$go" env GOVERSION 2>/dev/null | sed -n 's/^go1\.\([0-9]*\).*/\1/p' || true)
    [[ ${minor:-0} -ge 21 ]] || die "${go} is too old, install Go from https://go.dev/dl/"
    # Limit parallel compile jobs on boards with little memory
    cores=$(nproc)
    jobs=$(awk '/^MemAvailable/ {print int($2 / 400000)}' /proc/meminfo)
    [[ $jobs -ge 1 ]] || jobs=1
    [[ $jobs -le $cores ]] || jobs=$cores

    log "Building dezkvmd (the first build takes a few minutes)"
    run ${AS_OWNER[@]+"${AS_OWNER[@]}"} make -C "$SCRIPT_DIR" build "GO=${go}" "GO_P=${jobs}" || die "the build failed"
    run install -m 0755 -o "$OWNER" "${SCRIPT_DIR}/build/dezkvmd" "$BINARY"
}

install_packages
GO_BIN=$(find_go || true)
if [[ $NO_BUILD -eq 0 && -n $GO_BIN ]]; then
    build_dezkvmd "$GO_BIN"
elif [[ -x $BINARY ]]; then
    [[ $NO_BUILD -eq 1 ]] || warn "Go is not installed, using the existing ${BINARY}"
else
    die "there is no ${BINARY}, and building it needs Go from https://go.dev/dl/"
fi

# ------------------------------------------------------- hardware encoder

# detect_platform prints rockchip, allwinner, intel or other
detect_platform() {
    local compatible
    compatible=$(tr '\0' '\n' </proc/device-tree/compatible 2>/dev/null || true)
    if grep -q '^rockchip,' <<<"$compatible"; then
        echo rockchip
    elif grep -qE '^allwinner,(sun50i-h61[68]|sun8i-h3|sun8i-h2-plus)$' <<<"$compatible"; then
        echo allwinner
    elif grep -q 'GenuineIntel' /proc/cpuinfo 2>/dev/null; then
        echo intel
    else
        echo other
    fi
}

ffmpeg_has_encoder() { # bin encoder
    local list
    list=$("$1" -hide_banner -encoders 2>/dev/null || true)
    grep -q " $2 " <<<"$list"
}

setup_rockchip_encoder() {
    if [[ -x $RKMPP_FFMPEG ]] && ffmpeg_has_encoder "$RKMPP_FFMPEG" h264_rkmpp; then
        log "Rockchip hardware encoder already installed (${RKMPP_FFMPEG})"
        return
    fi
    if [[ ! -e /dev/mpp_service ]]; then
        warn "This Rockchip board has no /dev/mpp_service: the hardware encoder needs the board vendor's kernel. Skipping."
        return
    fi
    [[ -f $RKMPP_SCRIPT ]] || { warn "missing ${RKMPP_SCRIPT}, skipping"; return; }
    log "Rockchip SoC detected. WebRTC streaming can use the hardware H.264 encoder"
    log "(about 2 CPU cores less than software encoding at 1080p). This builds"
    log "ffmpeg-rockchip into /opt/ffmpeg-rkmpp (system ffmpeg is untouched), ~10-30 min."
    if ask "Install hardware encoder support now?" y; then
        if [[ $ASSUME_YES -eq 1 ]]; then
            run bash "$RKMPP_SCRIPT"
        else
            run bash "$RKMPP_SCRIPT" </dev/tty
        fi
    else
        log "Skipped. You can install it later with: sudo ${RKMPP_SCRIPT}"
    fi
}

setup_allwinner_encoder() {
    local state
    state=$(bash "$CEDRUS_SCRIPT" --status)
    case "$state" in
        installed) log "Allwinner hardware encoder driver already installed"; return ;;
        available) ;;
        *)         warn "No hardware encoding: ${state}"; return ;;
    esac
    log "Allwinner board detected. WebRTC streaming can use the hardware H.264 encoder"
    log "(at 1080p, 25 fps instead of 7 on an H618, 12 instead of 7 on an H3). This builds"
    log "a kernel driver and loads it now and at every boot."
    warn "the driver is EXPERIMENTAL. A bug in it can crash the board or corrupt files, so back up the SD card first."
    if ask "Install the experimental hardware encoder driver?" n; then
        run bash "$CEDRUS_SCRIPT" || warn "continuing without the hardware encoder, WebRTC mode uses software encoding"
    else
        log "Skipped. You can install it later with: sudo ${CEDRUS_SCRIPT}"
    fi
}

setup_intel_encoder() {
    if ! command -v apt-get >/dev/null; then
        warn "Intel CPU detected but apt-get is missing: install your distribution's VA-API driver (intel-media-va-driver or i965-va-driver) for hardware encoding"
        return
    fi
    local pkgs=(ffmpeg vainfo intel-media-va-driver)
    # Pre-Broadwell iGPUs (e.g. Celeron 1037U, Atom Z8350) need the older i965 driver
    if apt-cache show i965-va-driver >/dev/null 2>&1; then
        pkgs+=(i965-va-driver)
    fi
    # intel-media-va-driver-non-free has the full encoder on Debian
    if apt-cache show intel-media-va-driver-non-free >/dev/null 2>&1; then
        pkgs=("${pkgs[@]/intel-media-va-driver/intel-media-va-driver-non-free}")
    fi
    local missing=()
    for p in "${pkgs[@]}"; do
        dpkg -s "$p" >/dev/null 2>&1 || missing+=("$p")
    done
    if [[ ${#missing[@]} -eq 0 ]]; then
        log "Intel VA-API drivers already installed"
        return
    fi
    log "Intel CPU detected. WebRTC streaming can use the Quick Sync hardware encoder through VA-API."
    if ask "Install the VA-API drivers (${missing[*]})?" y; then
        run apt-get update
        run env DEBIAN_FRONTEND=noninteractive apt-get install -y "${missing[@]}"
    else
        log "Skipped. dezkvmd falls back to software encoding in WebRTC mode."
    fi
}

if [[ $SKIP_ENCODER -eq 0 ]]; then
    case "$(detect_platform)" in
        rockchip) setup_rockchip_encoder ;;
        allwinner) setup_allwinner_encoder ;;
        intel)    setup_intel_encoder ;;
        *)        log "No supported hardware encoder for this board; WebRTC mode uses software encoding (MJPEG mode is unaffected)." ;;
    esac
fi

# --------------------------------------------------------------- settings

# Versions before config/dezkvm.db kept the password and settings elsewhere
if [[ -e "${SCRIPT_DIR}/config/sys.db" && ! -e "${SCRIPT_DIR}/config/dezkvm.db" ]]; then
    warn "this version has a new settings file. The old password and preferences are not taken over, the page asks for them again."
fi

# ------------------------------------------------------------------- user

if ! id "$APP_USER" >/dev/null 2>&1; then
    log "Adding the user ${APP_USER} for the service, nobody can log in with it"
    run useradd --system --user-group --no-create-home --home-dir /nonexistent --shell "$(command -v nologin || echo /usr/sbin/nologin)" "$APP_USER"
fi

# The user has to get to this folder. Home folders are often closed.
as_app() { runuser -u "$APP_USER" -- "$@"; }
reachable() { as_app test -r "${SCRIPT_DIR}/www/index.html" && as_app test -x "$BINARY"; }

if [[ $DRY_RUN -eq 0 ]] && ! reachable; then
    closed=()
    folder=$SCRIPT_DIR
    while [[ $folder != / ]]; do
        [[ $(( 0$(stat -c %a "$folder") & 1 )) -eq 1 ]] || closed+=("$folder")
        folder=$(dirname "$folder")
    done
    if [[ ${#closed[@]} -gt 0 ]]; then
        warn "the service runs as the user ${APP_USER}, which cannot get through: ${closed[*]}"
        if ask "Let other users of this system pass through these folders (chmod o+x, they still cannot list them)?" y; then
            chmod o+x -- "${closed[@]}"
        fi
    fi
    reachable || die "the user ${APP_USER} cannot read ${SCRIPT_DIR}. Move the folder, for example to /opt/dezkvmd, or make www/ and dezkvmd readable for everybody."
fi

# Drives are mounted here, only by root
run install -d -m 0755 -o root -g root "${SCRIPT_DIR}/mnt"

# The groups that may use capture cards, serial ports, sound and encoders
APP_GROUPS=()
for group in video audio render dialout; do
    getent group "$group" >/dev/null && APP_GROUPS+=("$group")
done
getent group dialout >/dev/null || APP_GROUPS+=(uucp) # Arch

# The Rockchip encoder belongs to root unless somebody says otherwise
if [[ -e /dev/mpp_service ]]; then
    log "Letting the group video use the Rockchip encoder (${UDEV_FILE})"
    if [[ $DRY_RUN -eq 0 ]]; then
        cat > "$UDEV_FILE" <<'RULES'
# Written by install_service.sh of dezkvmd: hardware video encoding without root
KERNEL=="mpp_service", GROUP="video", MODE="0660"
KERNEL=="rga", GROUP="video", MODE="0660"
SUBSYSTEM=="dma_heap", GROUP="video", MODE="0660"
RULES
        udevadm control --reload
        udevadm trigger --action=change --sysname-match=mpp_service --sysname-match=rga
        udevadm trigger --action=change --subsystem-match=dma_heap
        udevadm settle --timeout=10 || true
    fi
fi

# ---------------------------------------------------------------- service

# A dezkvmd started by hand (e.g. ./start.sh) holds the port and devices
if [[ $DRY_RUN -eq 0 ]]; then
    manual_pids=$(pgrep -x dezkvmd || true)
    service_pid=$(systemctl show -p MainPID --value "$SERVICE_NAME" 2>/dev/null || echo 0)
    helper_pid=$(systemctl show -p MainPID --value "$HELPER_NAME" 2>/dev/null || echo 0)
    for pid in $manual_pids; do
        if [[ $pid != "$service_pid" && $pid != "$helper_pid" ]]; then
            warn "dezkvmd is already running outside systemd (PID $pid). Stop it before the service starts."
        fi
    done
fi

# systemd needs paths with spaces quoted in ExecStart
unit_content="[Unit]
Description=DezKVM daemon (dezkvmd)
After=network-online.target ${HELPER_NAME}.service
Wants=network-online.target ${HELPER_NAME}.service

[Service]
Type=simple
# dezkvmd reads ./config relative to this folder
WorkingDirectory=${SCRIPT_DIR}
# The settings may belong to somebody else after a start by hand with sudo. The
# group is the one of this folder.
ExecStartPre=+install -d -m 0750 config isostore thumb
ExecStartPre=+chown -RHh ${APP_USER}:$(stat -c %g "$SCRIPT_DIR") config isostore thumb
ExecStart=\"${BINARY}\" -mode=ipkvm
Restart=on-failure
RestartSec=3
# What needs root is done by ${HELPER_NAME}
User=${APP_USER}
SupplementaryGroups=${APP_GROUPS[*]}
# For ports below 1024
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
RestrictNamespaces=yes
RestrictSUIDSGID=yes
# No ProtectSystem and the like: they would hide drives that are mounted later
# Give WebRTC encoders and USB devices time to close. Only dezkvmd is told to
# stop, it ends ffmpeg by itself.
KillMode=mixed
TimeoutStopSec=15

[Install]
WantedBy=multi-user.target
"

helper_content="[Unit]
Description=DezKVM helper for USB drives and power (dezkvmd)
# Starts and stops together with dezkvmd
PartOf=${SERVICE_NAME}.service

[Service]
Type=notify
WorkingDirectory=${SCRIPT_DIR}
ExecStart=\"${BINARY}\" -mode=helper
RuntimeDirectory=${SERVICE_NAME}
Restart=on-failure
RestartSec=1
# Mounting NTFS drives leaves a program running, which has to stay
KillMode=process
# It never uses the network
RestrictAddressFamilies=AF_UNIX AF_NETLINK
"

if [[ $DRY_RUN -eq 1 ]]; then
    log "Would write ${UNIT_FILE}:"
    printf '%s' "$unit_content" | sed 's/^/    /'
    log "Would write ${HELPER_FILE}:"
    printf '%s' "$helper_content" | sed 's/^/    /'
else
    printf '%s' "$unit_content" > "$UNIT_FILE"
    printf '%s' "$helper_content" > "$HELPER_FILE"
    chmod 0644 "$UNIT_FILE" "$HELPER_FILE"
    log "Wrote ${UNIT_FILE} and ${HELPER_FILE}"
fi

# listening_port waits until the service listens and prints its port
listening_port() {
    local pid port
    for _ in $(seq 60); do
        systemctl is-active --quiet "$SERVICE_NAME" || return 1
        pid=$(systemctl show -p MainPID --value "$SERVICE_NAME")
        port=$(ss -Hltnp | grep "pid=${pid}," | awk '{print $4}' | sed 's/.*://' | head -n 1 || true)
        [[ -n $port ]] && { echo "$port"; return 0; }
        sleep 1
    done
    return 1
}

run systemctl daemon-reload
run systemctl enable "$SERVICE_NAME"
if [[ $NO_START -eq 1 ]]; then
    log "Service installed and enabled, start it with: sudo systemctl start ${SERVICE_NAME}"
else
    # restart picks up a new binary or path when the service already ran
    run systemctl restart "$SERVICE_NAME"
    if [[ $DRY_RUN -eq 0 ]]; then
        log "Waiting for dezkvmd to start"
        if port=$(listening_port); then
            log "dezkvmd is running. Open https://$(hostname -I 2>/dev/null | awk '{print $1}'):${port}"
            log "On a new host the page asks for a user name and password for the first user"
            systemctl is-active --quiet "$HELPER_NAME" ||
                warn "${HELPER_NAME} is not running, so USB drives cannot be used. Log: journalctl -u ${HELPER_NAME} -n 50"
        else
            warn "dezkvmd is installed but did not start. Its last messages:"
            journalctl -u "$SERVICE_NAME" -n 8 --no-pager -o cat >&2 || true
            warn "systemd tries again every few seconds. Full log: journalctl -u ${SERVICE_NAME} -n 50"
            exit 1
        fi
    fi
fi
log "Logs: journalctl -u ${SERVICE_NAME} -u ${HELPER_NAME} -f    Remove: sudo ${SCRIPT_DIR}/uninstall_service.sh"
