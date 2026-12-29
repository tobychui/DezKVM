# Work summary: hardware H.264 encoding on the Orange Pi Zero 3 (H618)

State on 2026-12-25, branch `v2`. How to build and load the driver is in
[README.md](README.md). This file records what was done, what was measured and
what is still open, because the test setup will be taken apart.

## Result

dezkvmd streams 1080p over WebRTC with the H618 hardware encoder, on the
official Orange Pi image (Debian 11, kernel `6.1.31-sun50iw9`). "Auto" picks it
once the driver is loaded.

| Commit | Content |
|---|---|
| `4396dfc` | Kernel driver: the image's `sunxi-cedrus` plus the encoder patches from Armbian, and static tests |
| `5b2b68b` | dezkvmd backend in `mod/videnc`, and support for ffmpeg before 5.1 |

## How it works

```
capture card -> JPEG -> 3 ffmpeg processes -> cedrus_convert -> encoder -> H.264 -> WebRTC
                        (decode, in parallel)  (C, to NV12)     (/dev/videoN)
```

- **No vendor library.** Allwinner's encoder library is closed. The encoder is
  used through the standard V4L2 memory-to-memory interface instead.
- **Rate control is ours** (`cedrus.go`). The hardware only takes a fixed QP, so
  dezkvmd picks one per frame. A frame that comes out too large is encoded again
  as a coarser keyframe, at most 3 tries.
- **JPEG decoding is the bottleneck**, not the encoder. One core manages 17 to 30
  frames per second at 1080p. Go's `image/jpeg` needs 160 to 200 ms per frame, so
  ffmpeg does it, in three processes that each handle one frame at a time.
- **The conversion to NV12** takes 5.8 ms per 1080p frame.
- **Colour information** is added to the stream by dezkvmd, the driver does not
  write it.

## Measured on the board

Encoder alone, 1080p with 30 fps input. Delay is from captured frame to encoded
frame, without network and browser. CPU is the share of all four cores.

| Input | Frame rate | Delay (median) | CPU |
|---|---|---|---|
| Live HDMI desktop | 30 fps | 49 ms | 39% |
| Full-screen motion | 28.5 fps including startup | 59 ms | 46% |
| Both at once | 27 and 25 fps including startup | 98 and 142 ms | 92% |

Whole dezkvmd, live capture at 25 fps: 25 fps with the hardware encoder, 7 fps
with libx264.

Bitrate with full-screen motion: 3781 of 4000 kbps, and 1488 of 1500 kbps.

## Tested

- Driver: static tests, 2250 frames in a row, two encodes in parallel, unloading
  and loading again. `v4l2-compliance` passes 41 of 46 tests. Four failures come
  from a format flag that the old tool does not know, the fifth ("Requests") was
  not investigated.
- Backend: the `mod/videnc` tests on the board, including corrupt frames and
  closing while streaming. The race detector does not link on Debian 11, so it
  only ran on a PC, without the hardware part.
- Real WebRTC playback in a browser through a test page: 557 frames, none lost.
- `v2` of dezkvmd, installed with `install_service.sh`, with two port units on v2
  firmware: 25 fps on both at the same time for 20 seconds, no packets lost.

## Not tested

- Running for hours or days. The longest runs were minutes.
- A real reboot with the driver installed. Loading at boot was only simulated.
- The changes in `mod/videnc` on Rockchip and Intel boards.
- Other H616/H618 boards and other kernels.

## Known issues and ideas

- The kernel log showed two `cma_alloc` failures during the stress test. No
  encode failed.
- This driver does not announce 10-bit HEVC *decoding*, the stock one does.
  dezkvmd does not use it.
- The other backends read `-f mjpeg`, which delays every frame by one frame
  interval. `-f mpjpeg` with a Content-Length does not. Not changed, because it
  has to be tested on those boards.
- `mod/webrtcstream` sends a frame of the other backends when the next one starts,
  which is one more frame of delay. This encoder hands over whole frames.

## Orange Pi Zero (H2+/H3), 2026-12-27

Armbian community build 26.2.0-trunk.464 (Debian 13), kernel
`6.12.74-current-sunxi`, 512 MB RAM, ffmpeg 7.1.3.

| Encoder alone | Time per frame |
|---|---|
| 1920x1080 | 10.5 ms |
| 1280x720 | 4.8 ms |
| 640x480 | 1.7 ms |

| dezkvmd pipeline, 30 fps input | Hardware | libx264 |
|---|---|---|
| 1080p, colour bars / busy picture | 12.8 / 12.1 fps | 8.3 / 6.6 fps |
| 720p, colour bars / busy picture | 28.2 / 25.6 fps | 19.0 / 15.1 fps |

JPEG decoding on the CPU is the limit: one core alone manages about 21 fps at
1080p with the colour bars, and three decoders at once do not add up. About 75
to 80% of the CPU is busy.

Tested: all sizes of the capture card between 320x240 and 1920x1080 compared with
the source, 186 repeated encodes with identical output, two streams at once,
reloading, and the hardware tests of `mod/videnc`. A build with guard areas
showed that the hardware writes only inside its buffers. It does not use the
motion vector and deblocking buffers on this chip.

Installer: installation from nothing (221 s, at least 251 MB of memory free),
again with the headers in place (87 s), a real reboot, and uninstalling. For the
crash protection the board was reset with SysRq at the moment of `insmod`, without
a shutdown: the marker file was on the SD card, and the next boot left the driver
out. This matters because Armbian mounts the card with `commit=120`.

WebRTC in a browser (Chromium, wired network, 720p at 30 Hz, a Windows 11 desktop
that hardly moved, dezkvmd installed as a service):

| Encoder, sound | Measured for | Frame rate | CPU (4 cores) |
|---|---|---|---|
| Hardware, in WebRTC | 65 s | 20 fps | 84% |
| Hardware, outside WebRTC | 348 s | 23 fps | 83% (over 30 s) |
| Hardware, none | 26 s | 25 fps | 81% |
| libx264, in WebRTC | 25 s | 13 fps | 95% |

In the 348 s dezkvmd stayed at 48 MB, at least 275 MB of memory were free, and the
chip went from 63 to 69 °C and was still getting warmer.
It slows down from 75 °C on, which was not reached.

In that run the browser held the pictures back for 160 ms (median). Two changes in
dezkvmd fixed this: pictures have the time at which they are sent (before, the clock
of the video ran at 0.79 of the real one, because 24 of 30 pictures per second came),
and the encoder hands over whole pictures. Old and new on the same evening:

| dezkvmd | Measured for | Buffer (median, most) | Received to shown | Dropped |
|---|---|---|---|---|
| Before | 223 s | 94 ms, 332 ms | 128 ms | 23 |
| After | 361 s | 9 ms, 17 ms | 29 ms | 0 |
| After, sound in WebRTC | 119 s | 11 ms, 19 ms | 31 ms | 0 |

Which of the two changes does how much was not measured. Small test pictures from
libx264 on a PC, with the same uneven frame rate, did not show the problem before
the change either, in Edge and in Firefox, so the other backends may gain nothing.
The first run also had three pauses of about 0.6 s in its first 95 s. They did not
come back, and their cause is not known.

Not tested: hours of streaming, 1080p in a browser, Firefox with this encoder, a
moving picture, a kernel update, and the H616/H618 after these changes, including
those to `install_driver.sh` and `load.sh`.

The board has no kernel headers and Armbian only offers those of newer kernels,
see `prepare_kernel.sh` for how they are made. The stock driver is blocked in
`/etc/modprobe.d/blacklist-orangepizero.conf`.
