#!/bin/bash

# -----------------------------------------------------------------------------
# Writes the USB properties of a CH9329 keyboard chip that already runs at
# 115200 baud (see configure_chip.sh for a new chip).
#
# Stop dezkvmd first (sudo systemctl stop dezkvmd), it uses the same serial port.
#
# Usage: ./update_chip_properties.sh [serial device]      (default /dev/ttyUSB0)
#
# Author: toby@aroz.org
#
# License: GPLv3
# -----------------------------------------------------------------------------
sudo ./dezkvmd -mode=updateprop -device="${1:-/dev/ttyUSB0}"
