#!/usr/bin/env bash
#
# install_driver.sh
#
# Builds the cedrus driver with the H.264 encoder, runs the static tests on it,
# and loads it now and at every boot (cedrus-h264-enc.service). Everything is
# installed to /opt/cedrus-h264-enc, the standard driver in /lib/modules is not
# touched.
#
# Boards: H616/H618 with the official Orange Pi image (kernel 6.1), and H3/H2+
# with Armbian (kernel 6.12). On the H3 it also prepares the kernel headers, see
# prepare_kernel.sh. That downloads about 150 MB the first time.
#
# The driver is experimental and can crash the board, see README.md.
#
# Usage:
#   sudo ./install_driver.sh               Build, test, install and load
#   sudo ./install_driver.sh --uninstall   Remove it, back to the standard driver
#   ./install_driver.sh --status           Print "available", "installed", or why
#                                          this board is not supported
#
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
PREFIX=/opt/cedrus-h264-enc
SERVICE=cedrus-h264-enc
UNIT_FILE=/etc/systemd/system/${SERVICE}.service
KVER="$(uname -r)"
KDIR="/lib/modules/${KVER}/build"
OWN_KDIR="${PREFIX}/build-${KVER}" # made by prepare_kernel.sh

log()  { printf '\033[1;32m[cedrus]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[cedrus] warning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[cedrus] error:\033[0m %s\n' "$*" >&2; exit 1; }

# Identifies the driver version, to see whether the installed one is current
source_hash() { cat "$HERE"/driver/Makefile "$HERE"/driver/*.[ch] "$HERE"/load.sh | sha256sum | cut -d' ' -f1; }

# soc prints h616, h3 or nothing
soc() {
    local compatible
    compatible="$(tr '\0' '\n' </proc/device-tree/compatible 2>/dev/null)" || true
    if grep -qE '^allwinner,sun50i-h61[68]$' <<<"$compatible"; then
        echo h616
    elif grep -qE '^allwinner,sun8i-h(3|2-plus)$' <<<"$compatible"; then
        echo h3
    fi
}

has_kheaders() { [[ -e /sys/kernel/kheaders.tar.xz ]] || compgen -G "/lib/modules/${KVER}/kernel/kernel/kheaders.ko*" >/dev/null; }

status() {
    local soc
    soc="$(soc)"
    if [[ -z $soc ]]; then
        echo "this is not an Allwinner H616, H618, H3 or H2+ board"
    elif [[ $soc == h616 && $KVER != 6.1.*-sun50iw9 ]]; then
        echo "the encoder driver only supports the official Orange Pi image with kernel 6.1 (this is ${KVER})"
    elif [[ $soc == h3 && $KVER != 6.12.*-sunxi ]]; then
        echo "the encoder driver only supports Armbian with kernel 6.12 on this board (this is ${KVER})"
    elif [[ $soc == h3 && ! -d $KDIR ]] && ! has_kheaders; then
        echo "the kernel headers are not installed (${KDIR}), and this kernel does not include a copy of them"
    elif [[ -f $PREFIX/$KVER/sunxi-cedrus.ko && ! -e $PREFIX/loading ]] \
        && [[ $(cat "$PREFIX/$KVER/source.sha256" 2>/dev/null) == "$(source_hash)" ]] \
        && systemctl is-enabled --quiet "$SERVICE" 2>/dev/null; then
        echo installed
    else
        echo available
    fi
}

uninstall() {
    [[ -d $PREFIX || -f $UNIT_FILE ]] || { log "The encoder driver is not installed"; return; }
    systemctl disable --now "$SERVICE" 2>/dev/null || true
    if [[ -x $PREFIX/load.sh ]] && ! "$PREFIX/load.sh" unload; then
        warn "the driver is in use and stays loaded until the next reboot"
    fi
    rm -f "$UNIT_FILE"
    systemctl daemon-reload
    rm -rf -- "$PREFIX"
    log "Removed the encoder driver"
}

# Runs a build. On a board with little memory it gets a limit, so that the
# build is stopped when it needs too much, and not the whole system.
build() {
    local total available
    total=$(awk '/^MemTotal/ {print $2}' /proc/meminfo)
    available=$(awk '/^MemAvailable/ {print $2}' /proc/meminfo)
    if [[ $total -ge 716800 ]] || ! command -v systemd-run >/dev/null; then
        "$@"
        return
    fi
    [[ $available -ge 204800 ]] || die "less than 200 MB of memory is free, stop other programs first (such as dezkvmd)"
    systemd-run --scope --quiet -p "MemoryMax=$((available - 65536))K" nice -n 10 "$@"
}

install_headers() {
    [[ -d $KDIR ]] && return
    if [[ $(soc) == h3 ]]; then
        local pkgs=() cmd
        for cmd in gcc make bc flex bison curl; do
            command -v "$cmd" >/dev/null || pkgs+=("$cmd")
        done
        command -v xz >/dev/null || pkgs+=(xz-utils)
        if [[ ${#pkgs[@]} -gt 0 ]]; then
            log "Installing ${pkgs[*]}"
            env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${pkgs[@]}"
        fi
        # Those of earlier kernels are of no use anymore
        local old
        for old in "$PREFIX"/build-*; do
            [[ ! -d $old || $old == "$OWN_KDIR" ]] || rm -rf -- "$old"
        done
        [[ -e $OWN_KDIR/.prepared-$KVER ]] || log "Preparing the kernel headers (about 3 minutes)"
        build bash "$HERE/prepare_kernel.sh" "$OWN_KDIR" || die "could not prepare the kernel headers, nothing was installed"
        KDIR="$OWN_KDIR"
        return
    fi
    # The Orange Pi image ships the matching package without installing it
    local debs=(/opt/linux-headers-*sun50iw9*.deb)
    [[ -f ${debs[0]} ]] || die "the kernel headers are missing (${KDIR}) and there is no package for them in /opt"
    log "Installing the kernel headers from ${debs[0]}"
    env DEBIAN_FRONTEND=noninteractive apt-get install -y "${debs[0]}"
    [[ -d $KDIR ]] || die "${debs[0]} does not match the running kernel ${KVER}"
}

case "${1:-}" in
--status)    status; exit 0 ;;
--uninstall) [[ $EUID -eq 0 ]] || die "run this script as root"; uninstall; exit 0 ;;
"")          ;;
*)           sed -n '2,/^set -euo/p' "$0" | sed -e '/^set -euo/d' -e 's/^# \{0,1\}//'; exit 2 ;;
esac

[[ $EUID -eq 0 ]] || die "run this script as root"
state=$(status)
[[ $state == available || $state == installed ]] || die "$state"
install_headers

TMP="$(mktemp -d)"
trap 'rm -rf -- "$TMP"' EXIT
log "Building and testing the driver (about a minute)"
KDIR="$KDIR" build bash "$HERE/static_test.sh" --save "$TMP/sunxi-cedrus.ko" || die "the static tests failed, nothing was installed"

install -d -m 0755 "$PREFIX" "$PREFIX/$KVER"
install -m 0644 "$TMP/sunxi-cedrus.ko" "$PREFIX/$KVER/sunxi-cedrus.ko"
install -m 0755 "$HERE/load.sh" "$PREFIX/load.sh"
source_hash >"$PREFIX/$KVER/source.sha256"
rm -f "$PREFIX/loading"

cat >"$UNIT_FILE" <<UNIT
[Unit]
Description=H.264 hardware encoder driver for dezkvmd (Allwinner)
# dezkvmd still starts, with software encoding, when this fails
Before=dezkvmd.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=${PREFIX}/load.sh load
TimeoutStartSec=60

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable "$SERVICE"

# Also replaces an older version of the encoder driver that is still loaded
if ! "$PREFIX/load.sh" unload; then
    warn "the video engine is in use, the new driver will be loaded at the next boot"
elif systemctl restart "$SERVICE"; then
    log "The encoder driver is loaded, and will be at every boot"
else
    journalctl -u "$SERVICE" -n 5 --no-pager -o cat >&2 || true
    die "the encoder driver did not load, the standard one is still in use"
fi
