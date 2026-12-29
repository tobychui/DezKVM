# DezKVM AUX MCU Protocol v2

This is the serial protocol between dezkvmd and the CH552G AUX MCU on the DezKVM
port module (USB mass storage switch, ATX control, status LED, UUID).

## Design goals

v1 used single ASCII command bytes, replies with no framing, and several modes
that lived in the MCU between commands. That caused these problems:

- When a reply was late or lost, the next reader picked up the wrong bytes and
  every reply after that was misaligned.
- A host crash between `p` (press) and `s` (release) left the power button held,
  which force-powers-off the remote PC.
- Shutdown had to send commands to restore the MCU's state, during a port close
  that can hang.

v2 follows these rules:

1. **Strict request/response.** The MCU only ever talks when asked. There are
   no auto-report modes.
2. **Framed, checksummed, tagged.** Every message has a sync byte, a length, a
   CRC and a sequence number that the reply echoes. The host can always resync
   and can tell a stale reply from the current one.
3. **Idempotent commands.** "Set X to Y" instead of "toggle X", so a retried
   command is harmless.
4. **No host-owned state in the MCU.** Timed actions (button presses) are done
   entirely in firmware with a hard maximum, so they always finish on their own.
5. **Safe on host loss.** When the host closes the port (DTR drops), the MCU
   releases both ATX buttons and shows the "disconnected" LED pattern. The host
   doesn't need to send anything on shutdown.
6. **Observable.** `GET_STATUS` returns everything the MCU knows, plus its
   uptime, so the host can query instead of caching. A drop in uptime means the
   MCU rebooted.
7. **Self-healing.** The firmware runs a hardware watchdog, and a partial frame
   is discarded after 50 ms of silence, so the parser can never stay stuck.

## Link settings

USB CDC ACM, 115200 8N1 (the baud rate is ignored by CDC but must **not** be
1200: CH55xDuino jumps into the bootloader when DTR drops at 1200 baud).

## Frame format

Both directions use the same frame:

| Offset | Size | Field   | Description                                            |
|-------:|-----:|---------|--------------------------------------------------------|
| 0      | 1    | SYNC    | Always `0xA5`                                          |
| 1      | 1    | LEN     | Number of bytes in CMD + SEQ + PAYLOAD (2 to 40)       |
| 2      | 1    | CMD     | Command ID. Replies use `CMD \| 0x80`                  |
| 3      | 1    | SEQ     | Chosen by the host, echoed unchanged in the reply      |
| 4      | n    | PAYLOAD | `LEN - 2` bytes                                        |
| 4 + n  | 1    | CRC     | CRC-8 (poly `0x07`, init `0x00`, no reflection, no final XOR) over LEN, CMD, SEQ and PAYLOAD |

The largest frame is 43 bytes (LEN = 40), which fits in one 64-byte USB packet.

### Reply payload

Every reply payload starts with a status byte:

| Status | Name        | Meaning                                    |
|-------:|-------------|--------------------------------------------|
| `0x00` | OK          | Command executed                           |
| `0x01` | UNKNOWN_CMD | The MCU does not implement this command    |
| `0x02` | BAD_ARG     | Wrong payload length or out-of-range value |

Frames with a bad CRC or an invalid LEN are **dropped silently**. The host sees
a timeout and retries with a new SEQ.

### Parser rules (MCU side)

- Bytes outside a frame are ignored, except a bare `u` (`0x75`), which gets the
  legacy v1 UUID reply (see below).
- If more than **50 ms** pass between two bytes of the same frame, the partial
  frame is discarded.
- Commands are executed in order; replies are sent before the next frame is
  read.

### Host rules

- Only one request is in flight at a time.
- Before a request, throw away any pending input. After sending it, scan for
  `0xA5`, check the CRC, and accept only a reply whose CMD is `request | 0x80`
  and whose SEQ matches. Discard everything else.
- On timeout, retry with a new SEQ. Every command is safe to repeat.

## Commands

All multi-byte integers are big-endian.

### `0x01` PING

Request payload: none.

Reply payload: `STATUS, PROTO_VER, FW_MAJOR, FW_MINOR, CAPS`

- `PROTO_VER` = `0x02`
- `CAPS` bit 0: ATX control is available

### `0x02` GET_UUID

Request payload: none.

Reply payload: `STATUS` + 36 ASCII bytes (UUID string, e.g.
`11a7c9ad-613f-4f75-890f-559c941749f4`). The first character is the device
category (`1` = KVM port), the second is the device type.

### `0x03` GET_STATUS

Request payload: none.

Reply payload: `STATUS, FLAGS, LED_MODE, RESET_CAUSE, UPTIME[4]`

| FLAGS bit | Meaning                                         |
|----------:|-------------------------------------------------|
| 0         | ATX power LED is on                             |
| 1         | ATX HDD LED is on                               |
| 2         | USB mass storage is on the remote PC side (0 = KVM side) |
| 3         | Power button is currently pressed               |
| 4         | Reset button is currently pressed               |
| 5         | Host is connected (DTR asserted)                |

`LED_MODE` uses the values from SET_LED. `UPTIME` is seconds since MCU boot
(u32).

`RESET_CAUSE` is why the MCU last started: `0` software reset, `1` power on,
`2` watchdog (the firmware or USB stack hung and was restarted), `3` reset pin.

### `0x10` SET_USB_SIDE

Request payload: `SIDE` (`0x00` = KVM host, `0x01` = remote PC).

The power to the USB drive is cut for 100 ms, the data lines are switched, and
power is restored. If the drive is already on the requested side, nothing
happens. The reply is sent **after** the switch has finished (about 110 ms).

Reply payload: `STATUS, SIDE` (the side now in effect).

### `0x20` PULSE_POWER / `0x21` PULSE_RESET

Request payload: `DURATION_MS[2]`, from 1 to 10000. `0` releases the button
immediately.

The button is pressed now and released by the firmware after `DURATION_MS`.
Sending the command again while the button is held restarts the timer with the
new duration. The reply is sent right away; poll `GET_STATUS` (bits 3 and 4)
to see when the press has ended.

Reply payload: `STATUS`.

### `0x22` RELEASE_BUTTONS

Request payload: none. Releases both ATX buttons immediately.

Reply payload: `STATUS`.

### `0x30` SET_LED

Request payload: `MODE`

| MODE | Pattern                    |
|-----:|----------------------------|
| 0    | Off                        |
| 1    | On                         |
| 2    | Slow blink (1000 ms)       |
| 3    | Fast blink (200 ms)        |

Reply payload: `STATUS`.

When the host disconnects (DTR drops), the LED returns to slow blink.

## Legacy discovery

A bare `u` byte received outside a frame is answered with the v1 UUID reply,
so older discovery code (dezkvmd's device sniffing) keeps working:

```
0x25 0x62 <36 ASCII bytes of UUID>
```

## Example

PING with SEQ `0x07`:

```
Host -> MCU: A5 02 01 07 D6
MCU -> Host: A5 07 81 07 00 02 02 00 01 0E
             |  |  |  |  |  |  |  |  '- CAPS (ATX available)
             |  |  |  |  |  |  |  '---- FW_MINOR
             |  |  |  |  |  |  '------- FW_MAJOR
             |  |  |  |  |  '---------- PROTO_VER
             |  |  |  |  '------------- STATUS OK
             |  |  |  '---------------- SEQ echoed
             |  |  '------------------- CMD | 0x80
             |  '---------------------- LEN
             '------------------------- SYNC
```
