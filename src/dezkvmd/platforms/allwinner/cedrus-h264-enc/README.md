# H.264 hardware encoder for Allwinner H616 / H618 / H3

Out-of-tree build of the `sunxi-cedrus` video engine driver with an H.264
encoder added. The driver that comes with these systems can only decode.

| Chip | System | Kernel | 1080p in dezkvmd |
|---|---|---|---|
| H616, H618 | Official Orange Pi image | `6.1.x-sun50iw9` | 25 fps |
| H3, H2+ | Armbian | `6.12.x-*-sunxi` | 12 fps (720p: 23 fps) |

> **Status: experimental.** Tested for minutes, not days, on one Orange Pi
> Zero 3 (H618) and one Orange Pi Zero (H2+). What was tested on which board is in
> [NOTES.md](NOTES.md). The WebRTC mode of dezkvmd uses the driver automatically
> once it is loaded ("V4L2 M2M — Orange Pi" in the settings).

## Install

`install_service.sh` in the dezkvmd folder detects the board and offers this
driver. To install or remove only the driver:

```bash
sudo ./install_driver.sh
sudo ./install_driver.sh --uninstall
```

It builds the driver, runs the static tests, copies it to `/opt/cedrus-h264-enc`
and loads it now and at every boot (`cedrus-h264-enc.service`). The standard
driver in `/lib/modules` is not touched. It is used again when

- the board crashed while loading the encoder driver, so that it cannot get
  stuck in a boot loop,
- the kernel was updated. Run the installer again to rebuild the driver.

Some Armbian images block the standard driver. It then stays out in these cases.

### H3 and H2+

Armbian's repository only has the headers of its newest kernel. When those of the
running kernel are not installed, `prepare_kernel.sh` makes them: the build system
comes from the kernel.org source, the headers from the running kernel itself. This
downloads about 150 MB the first time, and the result stays in
`/opt/cedrus-h264-enc` (about 90 MB). The first installation takes 4 minutes on an
Orange Pi Zero, later ones 90 seconds.

`apt upgrade` replaces kernel 6.12 with a newer one that this driver does not
support yet. To keep it:

```bash
sudo apt-mark hold linux-image-current-sunxi linux-dtb-current-sunxi
```

## Build and test (does not load anything)

On the H616/H618 the matching kernel headers ship with the image:

```bash
sudo apt install /opt/linux-headers-next-sun50iw9_1.0.4_arm64.deb
./static_test.sh
```

On the H3/H2+:

```bash
sudo ./prepare_kernel.sh /var/tmp/cedrus-kernel
KDIR=/var/tmp/cedrus-kernel ./static_test.sh
```

`static_test.sh` checks for compiler warnings, that the module matches the
running kernel and board, that every kernel symbol it needs is exported, and the
buffer arithmetic for every supported frame size.

## Before loading it

- **Back up the SD card.** The video engine has no IOMMU in this kernel's device
  tree, so a driver bug can overwrite any memory and crash the board or corrupt
  files.
- It replaces the stock `sunxi_cedrus` module. Do not install it to
  `/lib/modules`, so that a reboot restores the stock one.
- It only fits the exact kernel it was built for. Rebuild it after a kernel
  update.

## Load it by hand

`./static_test.sh --save sunxi-cedrus.ko` keeps the module that it tested.

```bash
sudo rmmod sunxi_cedrus
sudo modprobe -a v4l2-mem2mem videobuf2-dma-contig
sudo insmod sunxi-cedrus.ko
```

Restart dezkvmd afterwards. The stock driver is back after a reboot, and
dezkvmd then falls back to software encoding.

## Known limits

These matter to other programs, dezkvmd already deals with them (see
`mod/videnc/cedrus.go`):

- Input is NV12 only, and sizes are rounded up to a multiple of 16 (1080 becomes
  1088). Set the crop rectangle with `VIDIOC_S_SELECTION` to get 1080 lines.
- No bitrate control, only a fixed QP per frame type. The application has to
  adjust the QP to hold a bitrate.
- The stream does not say which colour range and matrix it uses.

JPEG decoding is not included, so the CPU still decodes the capture card's
frames. That is most of the remaining load: about 40% of all four cores for one
1080p30 stream, over 90% for two.

## Where the code comes from

| Part | Source |
|---|---|
| Base driver | [orangepi-xunlong/linux-orangepi](https://github.com/orangepi-xunlong/linux-orangepi), branch `orange-pi-6.1-sun50iw9`, commit `71144529b033` |
| Encoder and fixes | [armbian/build](https://github.com/armbian/build), `patch/kernel/archive/sunxi-7.3/patches.armbian`, commit `bb7e62d67a39` |

Armbian patches applied, all named `drv-staging-media-sunxi-cedrus-*.patch`:

1. `add-H616-H264-encoding` (Klebiano, based on Bootlin's encoder by Paul Kocialkowski)
2. `h264-enc-fixes` (Stefan Dej)
3. `h264-enc-keep-reference-buffers-in-context` (Stefan Dej)
4. `h264-enc-refuse-buffers-outside-the-VE-window` (D.R.racer)
5. `h264-enc-fix-the-frame-rate-in-the-VUI` (D.R.racer)
6. `h264-enc-restart-the-stream-after-a-failed-job` (D.R.racer)

Changes made for kernel 6.1:

- Set `file->private_data` in the encoder's `open()`. Newer kernels do this in
  `v4l2_fh_add()`.
- Merged the encoder hooks into the older 6.1 driver structure by hand.
- `cedrus_dma_usable()` rejects buffers that are above 4 GiB or not aligned to
  256 bytes, because there is no IOMMU to catch a bad address.
- The encoder is enabled for the H616/H618, and for the H3/H2+ (see below).

Changes made for the H3/H2+ and kernel 6.12:

- The H3 uses the register layout of Bootlin's original V3s encoder: full
  addresses, sizes in macroblocks, without register `0x9c` and PARA1 bit 27.
- The motion vector and deblocking registers get real buffers on the H3 too.
  Bootlin writes 0 there, which is the start of the RAM.
- `remove()` returns nothing since 6.11, and the queue's buffer count is read
  with `vb2_get_num_buffers()` since 6.8.
- `CEDRUS_DMA_ATTRS`: no `DMA_ATTR_NO_KERNEL_MAPPING` on 32-bit ARM. Nothing
  flushes the CPU cache for such buffers there, and old cache lines damaged the
  reference pictures.

The driver is GPL-2.0, see the header of each file.
