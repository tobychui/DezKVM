#!/usr/bin/env bash
#
# uninstall_service.sh
#
# Undoes install_service.sh: stops and removes the dezkvmd systemd services with
# their user, and the hardware encoder support if you agree. The dezkvmd folder with the binary
# and its config (password, preferences, certificates) is kept, delete it by
# hand to remove everything. Installed packages are kept too.
#
# Usage:
#   sudo ./uninstall_service.sh [options]
#
# Options:
#   -y, --yes          Answer yes to every question (keeps the Rockchip ffmpeg
#                      build, see --purge-ffmpeg)
#   --purge-ffmpeg     Also remove the Rockchip ffmpeg build in /opt/ffmpeg-rkmpp
#   --dry-run          Show what would be done without changing anything
#   -h, --help         Show this help
#
set -euo pipefail

SERVICE_NAME=dezkvmd
UNIT_FILE=/etc/systemd/system/${SERVICE_NAME}.service
HELPER_NAME=dezkvmd-helper
HELPER_FILE=/etc/systemd/system/${HELPER_NAME}.service
UDEV_FILE=/etc/udev/rules.d/60-dezkvm.rules
APP_USER=dezkvm
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
RKMPP_PREFIX=/opt/ffmpeg-rkmpp
CEDRUS_PREFIX=/opt/cedrus-h264-enc

ASSUME_YES=0
PURGE_FFMPEG=0
DRY_RUN=0

log()  { printf '\033[1;32m[dezkvmd]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[dezkvmd] warning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[dezkvmd] error:\033[0m %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed -e '/^set -euo/d' -e 's/^# \{0,1\}//'; exit 0; }
run() { if [[ $DRY_RUN -eq 1 ]]; then printf '  would run: %s\n' "$*"; else "$@"; fi; }
ask() {
    local question=$1 default=$2 reply hint
    [[ $ASSUME_YES -eq 1 ]] && return 0
    [[ $default == y ]] && hint='[Y/n]' || hint='[y/N]'
    if [[ -r /dev/tty ]] && { true </dev/tty; } 2>/dev/null; then
        read -r -p "$question $hint " reply </dev/tty || reply=''
    else
        reply=''
    fi
    reply=${reply:-$default}
    [[ $reply =~ ^[Yy] ]]
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        -y|--yes)       ASSUME_YES=1; shift ;;
        --purge-ffmpeg) PURGE_FFMPEG=1; shift ;;
        --dry-run)      DRY_RUN=1; shift ;;
        -h|--help)      usage ;;
        *)              die "unknown option: $1 (see --help)" ;;
    esac
done

if [[ $DRY_RUN -eq 0 && $EUID -ne 0 ]]; then
    die "run this script as root: sudo $0 $*"
fi
command -v systemctl >/dev/null || die "systemctl not found"

if [[ -f $UNIT_FILE ]] || systemctl list-unit-files "${SERVICE_NAME}.service" 2>/dev/null | grep -q "^${SERVICE_NAME}.service"; then
    installed_from=$(sed -n 's/^WorkingDirectory=//p' "$UNIT_FILE" 2>/dev/null || true)
    log "Removing the ${SERVICE_NAME} service${installed_from:+ (installed from ${installed_from})}"
    run systemctl stop "$SERVICE_NAME" || true
    run systemctl stop "$HELPER_NAME" 2>/dev/null || true
    run systemctl disable "$SERVICE_NAME" || true
    run rm -f "$UNIT_FILE" "$HELPER_FILE" "$UDEV_FILE"
    run systemctl daemon-reload
    run systemctl reset-failed "$SERVICE_NAME" "$HELPER_NAME" 2>/dev/null || true
    # The settings and images go to the owner of the folder
    if [[ -n $installed_from && -d $installed_from ]]; then
        for folder in config isostore thumb; do
            [[ ! -d "$installed_from/$folder" ]] || run chown -RHh "$(stat -c %u:%g "$installed_from")" "$installed_from/$folder"
        done
    fi
    if id "$APP_USER" >/dev/null 2>&1; then
        run userdel "$APP_USER" || warn "the user ${APP_USER} is still there"
    fi
    log "Service removed. The dezkvmd folder and its config were kept; run it by hand with ./start.sh"
else
    log "The ${SERVICE_NAME} service is not installed"
fi

if [[ -d $CEDRUS_PREFIX ]] && ask "Also remove the Allwinner hardware encoder driver and go back to the standard one?" y; then
    run bash "${SCRIPT_DIR}/platforms/allwinner/cedrus-h264-enc/install_driver.sh" --uninstall
fi

# The hardware encoder ffmpeg is shared by every checkout, so only remove it when asked
if [[ -d $RKMPP_PREFIX ]]; then
    if [[ $PURGE_FFMPEG -eq 1 ]] || { [[ $ASSUME_YES -eq 0 ]] && ask "Also remove the Rockchip hardware encoder ffmpeg in ${RKMPP_PREFIX}?" n; }; then
        run rm -rf -- "$RKMPP_PREFIX"
        log "Removed ${RKMPP_PREFIX}"
    fi
fi
