#!/bin/bash

# -----------------------------------------------------------------------------
# Configures a newly soldered CH9329 keyboard chip.
#
# New chips run at 9600 baud. This sets the default baud rate to 115200, which
# keyboard and mouse need, and writes the USB properties.
#
# The web page does the same under Settings, Developer, while dezkvmd runs.
#
# Stop dezkvmd first (sudo systemctl stop dezkvmd), it uses the same serial port.
#
# Usage: ./configure_chip.sh [serial device]      (default /dev/ttyUSB0)
#
# Author: toby@aroz.org
#
# License: GPLv3
# -----------------------------------------------------------------------------
sudo ./dezkvmd -mode=cfgchip -device="${1:-/dev/ttyUSB0}"
