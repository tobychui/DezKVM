#!/usr/bin/env bash
#
# load.sh
#
# Swaps the standard cedrus driver for the one with the H.264 encoder, or back.
# install_driver.sh copies it to /opt/cedrus-h264-enc, where
# cedrus-h264-enc.service runs it at every boot.
#
# The file "loading" exists while the driver is being loaded. If the board
# crashes at that point, the file is still there at the next boot and the
# standard driver is kept, so a bad driver cannot cause a boot loop.
#
# Usage:
#   load.sh load | unload
#
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
KO="${HERE}/$(uname -r)/sunxi-cedrus.ko"
MARK="${HERE}/loading"

# Some images block the standard driver (Armbian on the Orange Pi Zero), -b
# leaves it out there
load_standard() { modprobe -b sunxi_cedrus; }
encoder_loaded() { grep -qsx cedrus-enc /sys/class/video4linux/video*/name; }

case "${1:-}" in
load)
    if encoder_loaded; then
        echo "The encoder driver is already loaded"
        exit 0
    fi
    if [[ ! -f $KO ]]; then
        echo "There is no encoder driver for kernel $(uname -r), keeping the standard one. Run the dezkvmd installer again to build it." >&2
        exit 1
    fi
    if [[ -e $MARK ]]; then
        echo "The board stopped while loading the encoder driver last time, keeping the standard one. Run the dezkvmd installer again to retry." >&2
        exit 1
    fi
    for dep in $(modinfo -F depends "$KO" | tr ',' ' '); do
        modprobe "$dep" || exit 1
    done
    : >"$MARK" && sync "$MARK" "$HERE" || exit 1
    # udev may load the standard driver at the same moment during boot
    for _ in 1 2 3 4 5; do
        [[ -d /sys/module/sunxi_cedrus ]] && rmmod sunxi_cedrus
        insmod "$KO" && break
        sleep 1
    done
    result=0
    if encoder_loaded; then
        echo "Encoder driver loaded"
    else
        echo "Could not load the encoder driver, going back to the standard one" >&2
        rmmod sunxi_cedrus 2>/dev/null
        load_standard
        result=1
    fi
    rm -f "$MARK" && sync "$HERE"
    exit "$result"
    ;;
unload)
    encoder_loaded || exit 0
    rmmod sunxi_cedrus || exit 1
    load_standard
    ;;
*)
    echo "Usage: $0 load | unload" >&2
    exit 2
    ;;
esac
