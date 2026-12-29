# dezkvmd

The program that runs on the host of a DezKVM: a small Linux computer with one
or more DezKVM port units on its USB ports. It serves the web page for screen,
keyboard, mouse, power buttons and USB drive of every connected computer.

## What you need

- A 64-bit or 32-bit ARM or x86 computer running **Linux with systemd**. The
  installer gets its packages with `apt`, so Debian, Ubuntu, Armbian and the
  images of most board makers work without extra steps. For others see "Other
  computers" below.
- About 2 GB of free space and an internet connection for the build.
- Port units with the firmware
  [`usbkvm_fw_v2`](../../hardware/DezKVM%20Production/firmware/usbkvm_fw_v2). The older `usbkvm_fw`
  speaks another protocol and does not work with this version.

## Supported platforms

The page has two ways to show the remote screen:

- **MJPEG** is the default. It sends the pictures of the capture card as they
  are, needs no encoder and runs on every platform below. It needs a fast
  network, up to about 90 Mbit/s at 1080p.
- **WebRTC** sends H.264 at 0.5 to 50 Mbit/s. It needs an encoder. Without one in
  hardware the processor does the work, which is too slow for 1080p on small
  boards.

Only WebRTC depends on the platform:

| Platform | Hardware encoder | Set up by the installer | State |
|---|---|---|---|
| Rockchip RK3528, RK3566, RK3568, RK3576, RK3588 | Rockchip MPP | Yes, asks first | Not tested again since the rework of December 2026 |
| Allwinner H616, H618 | Cedrus, with the driver in this repository | Yes, asks first | **Experimental.** Tested on an Orange Pi Zero 3 with the official Orange Pi image |
| Allwinner H3, H2+ | Cedrus, with the driver in this repository | Yes, asks first | **Experimental.** Tested on an Orange Pi Zero with Armbian, kernel 6.12 |
| Intel with integrated graphics | Quick Sync through VA-API | Yes, asks first | Not tested again since the rework of December 2026 |
| Raspberry Pi with an H.264 encoder (up to Pi 4) | V4L2 M2M | Not needed | In the code, no test on record |
| Everything else | None, uses the processor | Not needed | Works as far as the processor is fast enough |

## Install

These steps are the same on every platform. Read the notes for your platform
further down first: some boards need a certain system image.

**1. Install the tools for the next steps.** `parted` is used later to format USB
drives.

```bash
sudo apt update
sudo apt install -y git curl parted
```

**2. Install Go.** The version in `apt` is often too old. Pick the name for your
processor:

| `dpkg --print-architecture` says | Use |
|---|---|
| `arm64` | `arm64` |
| `amd64` | `amd64` |
| `armhf` | `armv6l` |
| `i386` | `386` |

```bash
ARCH=arm64
curl -fLO "https://go.dev/dl/go1.26.2.linux-${ARCH}.tar.gz"
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf "go1.26.2.linux-${ARCH}.tar.gz"
```

The second to last command removes a Go that was installed there before. Any
version from 1.25 on will do, 1.26.2 is the one on the test board.

**3. Get the source.** The repository also holds 3D models and circuit boards.
This only unpacks the folder `src/dezkvmd`:

```bash
git clone --depth 1 --sparse https://github.com/tobychui/DezKVM.git
cd DezKVM
git sparse-checkout set src/dezkvmd
cd src/dezkvmd
```

dezkvmd runs from this folder and keeps its settings here, so put it where it can
stay.

**4. Run the installer.**

```bash
sudo ./install_service.sh
```

It installs the missing packages, builds dezkvmd, offers the hardware encoder of
your board, and starts two services that also start with the host:

| Service | Runs as | Does |
|---|---|---|
| `dezkvmd` | the user `dezkvm` | The page, video, keyboard, mouse, power buttons |
| `dezkvmd-helper` | root | Mounts and formats the USB drives of port units, restarts the host |

`sudo ./install_service.sh --dry-run` shows what it would do without changing
anything.

**5. Open the page.** The installer prints the address, normally
`https://<address of the host>:9000`. The browser warns about the certificate,
because the host made it itself.

On a new host the page asks for the name and password of the first user, who
becomes the admin. **Do this right away**: until then, anyone who can reach the
page can do it.

## Notes for each platform

### Rockchip

The encoder needs the **kernel of the board maker** (also called vendor or BSP
kernel). Check it before you start:

```bash
ls /dev/mpp_service
```

If the file is missing, use the image of the board maker, or an Armbian image
with the vendor kernel. With a mainline kernel everything else works, but WebRTC
uses the processor.

The usual ffmpeg can't use this encoder. When the installer asks

> Install hardware encoder support now? [Y/n]

answer yes. It then builds
[ffmpeg-rockchip](https://github.com/nyanmisaka/ffmpeg-rockchip) into
`/opt/ffmpeg-rkmpp`, which takes 10 to 30 minutes. The ffmpeg of the system stays
as it is. The installer also lets the service use `/dev/mpp_service`, through a
rule in `/etc/udev/rules.d/60-dezkvm.rules`.

To add the encoder later:

```bash
sudo ./platforms/rockchip/install_ffmpeg_rkmpp.sh
sudo systemctl restart dezkvmd
```

`--help` lists its options, for example `--jobs 1` for boards with little memory.

### Allwinner H616 / H618

For example the Orange Pi Zero 3. Use the **official Orange Pi image** with
kernel `6.1.x-sun50iw9`. Check it with `uname -r`. The encoder driver is built for
this kernel only, and the port units had USB problems with Armbian on this board.

The driver in that image can only decode, so this repository has its own:

> **Warning:** The driver is experimental. A bug in it can crash the board or
> damage files. Back up the SD card first.

When the installer asks

> Install the experimental hardware encoder driver? [y/N]

the default is no. With yes it builds the driver in about a minute, tests it and
loads it now and at every start. On an Orange Pi Zero 3, WebRTC at 1080p then runs
at 25 pictures per second instead of 7.

> **Note:** `install_service.sh -y` answers yes to every question, this one
> included. Add `--no-encoder` if you don't want the driver.

To add or remove only the driver:

```bash
sudo ./platforms/allwinner/cedrus-h264-enc/install_driver.sh
sudo ./platforms/allwinner/cedrus-h264-enc/install_driver.sh --uninstall
```

Restart dezkvmd afterwards. After a **kernel update** run the installer of the
driver again; until then the standard driver is used. If the board crashes while
the driver loads, the next start uses the standard one. More in the
[README of the driver](platforms/allwinner/cedrus-h264-enc/README.md).

### Allwinner H3 / H2+

For example the Orange Pi Zero, with **Armbian and kernel 6.12**. The driver, the
warning and the commands are the same as for the H616 / H618 above. Differences:

- The first installation of the driver takes about 4 minutes and downloads 150 MB.
  Building dezkvmd for the first time takes about 12 minutes.
- Use 720p. WebRTC runs at about 23 pictures per second there, and at 12 with
  1080p, because the processor has to decode the pictures of the capture card.
  Make 1280 × 720 at 20 Hz the default, see
  [Defaults for the hardware](#defaults-for-the-hardware).
- For that, turn on "Send the sound outside WebRTC" in the settings of the viewer.
  Otherwise it is about 20.
- `apt upgrade` installs a newer kernel that the driver does not support yet. To
  keep kernel 6.12:

```bash
sudo apt-mark hold linux-image-current-sunxi linux-dtb-current-sunxi
```

### Intel

For computers with Intel graphics. The installer offers the VA-API drivers from
`apt`: `intel-media-va-driver`, and `i965-va-driver` for processors before
Broadwell, such as the Celeron 1037U.

Nothing has to be built. If the encoder isn't found afterwards, `sudo vainfo`
shows whether the driver works; look for a line with `H264` and `EncSlice`.

### Raspberry Pi

Models up to the Pi 4 have an H.264 encoder that the usual ffmpeg can use, so the
installer has nothing to set up. It says "No supported hardware encoder for this
board", but dezkvmd looks for the encoder by itself when it starts. The Pi 5 has no
H.264 encoder and uses the processor.

### Other computers

AMD computers, virtual machines and other boards run dezkvmd without a hardware
encoder. MJPEG works as usual.

**Without `apt`**, install these yourself before you run the installer:

- `gcc`, `make` and the headers of `libv4l`
- `v4l2-ctl` (v4l-utils) and `arecord` (alsa-utils); dezkvmd doesn't start
  without these two
- `ffmpeg` with `libx264`, for WebRTC
- `parted`, `dosfstools`, `exfatprogs` and `ntfs-3g`, for USB drives

The kernel needs the drivers `uvcvideo`, `snd-usb-audio`, `ch341` and `cdc-acm`.
Nearly every distribution has them.

## Turn on WebRTC

1. Open **Settings > Hardware**. *Video encoders for WebRTC* lists every encoder,
   and why one is not available.
2. Open a port, then its settings panel, and set **Stream** to **WebRTC**. Leave
   **Encoder** on **Automatic**: it takes the hardware when it can.

Each port has its own setting. Firefox often shows WebRTC with delay, so MJPEG is
better there.

## Defaults for the hardware

Ports start with 1920 × 1080 at 25 Hz and MJPEG. If the board is too small for
that, set what suits it under **Settings > Developer > Defaults for this machine**.
Ports use these defaults until somebody chooses something else for them.

They are in the file `config/machine.json`, which can also be put there by hand
before the first start:

```json
{ "width": 1280, "height": 720, "fps": 20, "stream": "webrtc", "encoder": "auto", "bitrate_kbps": 4000 }
```

Fields that are missing have their built-in value. The factory reset keeps the file.

## Factory reset and copies of the SD card

**Settings > Developer > Factory reset** deletes all settings, users, keys, the
activity and the certificate, and the disk images if you want that. It keeps
`config/machine.json` and doesn't touch the operating system.

To prepare an SD card for copying, choose **Shut down** there. Then every copy makes
its own ID, certificate and SSH key at its first start. The operating system is
copied as it is, with its host name, passwords and its own SSH host keys. On a new
copy, the first one who opens the page creates the admin.

## Keys that your own computer takes

Alt+Tab, Ctrl+Alt+Del or the Windows key often don't reach the remote computer. Full
screen helps in Chrome and Edge. The **magic key** works in every browser. It is the
right Shift, until you choose another key or turn it off in the viewer under
**Keyboard and mouse**.

1. Press the magic key.
2. Press up to 6 keys one after the other, for example Ctrl, Alt and Del. The viewer
   shows them. Backspace takes the last one out.
3. Press the magic key again. All of them go out together. With no key left, this
   cancels.

## Use it from your own programs

**Scripts.** A REST API does what the page does with a port: screenshots, waiting
for a picture, keyboard and mouse, files, disk images and power buttons. Add a key
on the page **API keys**, then see the [reference with examples](mod/automation/API.md).
There is a [Python library](mod/automation/dezkvm.py) and an
[OpenAPI file](mod/automation/openapi.json), and DezKVM serves all three itself.

**Webhooks.** DezKVM can call Home Assistant, n8n or another address when a computer
is switched on or off, or when a copy has ended. Add them under **Settings >
Integrations**.

**AI agents.** Agents such as Claude Code connect over MCP. Add a token on the page
**AI agents**, which also shows the command for the agent.

## Update, options, uninstall

**Update.** Settings, users and images stay.

```bash
git pull
sudo ./install_service.sh
```

From a version before 26 December 2026, the old password and settings are not
taken over. The page asks for the first user again.

**Options of `install_service.sh`**

| Option | Meaning |
|---|---|
| `-y`, `--yes` | Answer yes to every question |
| `--no-build` | Use the existing `./dezkvmd` instead of building it |
| `--no-encoder` | Skip the hardware encoder |
| `--no-start` | Install the services, but don't start them now |
| `--dry-run` | Only show what would be done |

**Moved the folder?** Run the installer again from the new place.

**Uninstall.** This removes the services and their user, and asks about the
encoder. The folder with your settings and the installed packages stay.

```bash
sudo ./uninstall_service.sh
```

## Everyday commands

| To do | Command |
|---|---|
| See if it runs | `systemctl status dezkvmd dezkvmd-helper` |
| Follow the log | `journalctl -u dezkvmd -u dezkvmd-helper -f` |
| Restart | `sudo systemctl restart dezkvmd` |

The HTTPS port, a reverse proxy (for example [Zoraxy](https://zoraxy.aroz.org)), users
and a backup of the settings are under **Settings** in the page.

**Forgot the password?** Run this in the folder `dezkvmd`. It sets the password of
the first admin; add `-user <name>` for another user.

```bash
sudo systemctl stop dezkvmd
sudo ./dezkvmd -mode=setpw
sudo systemctl start dezkvmd
```

**What is kept where**

| Folder | Content |
|---|---|
| `config` | Settings, users, certificate, and the defaults for the hardware in `machine.json` |
| `isostore` | Image library |
| `thumb` | Small preview pictures, can be deleted |
| `mnt` | USB drives of the port units while they are mounted |

## Build on another computer

For boards that are too small for the build. On a Debian or Ubuntu PC (amd64) with
Go, in this folder:

```bash
./install_dependencies.sh --cross
make release-arm64
```

`make help` lists the other processors. Copy the whole folder to the board, put
`build/dezkvmd-linux-arm64` there as `dezkvmd`, make it executable, and install
without building:

```bash
sudo ./install_service.sh --no-build
```

The PC should not run a newer system than the board, otherwise the program may not
start there because of the C library.

## Troubleshooting

| Problem | Try |
|---|---|
| "the build failed" | Is Go 1.25 or newer in `/usr/local/go`? Is there free space and an internet connection? |
| "the user dezkvm cannot read ..." | The folder is inside a closed home folder. Answer yes when the installer offers to fix it, or move the folder, for example to `/opt` |
| The service doesn't start | `journalctl -u dezkvmd -n 50` |
| No port unit in the page | Try another cable or a USB hub with its own power supply, then see the command below |
| A port says "Limited" | Its port panel names the part that is missing |
| The page warns about bad wiring | The port unit keeps dropping off USB. Replace the cable, or use a powered hub |
| Small text is hard to read | Turn on **Sharpen** in the settings panel of the viewer. For a sharp picture without scaling, also turn off "Fit the picture to the window" |
| WebRTC is slow | See "Turn on WebRTC" above: is the hardware encoder available? |
| The picture pauses while you do something else | After 5 minutes in the background (another tab, minimised or covered) a window leaves the port to others. The title of the tab counts down before that. Turn on the reminder, or turn the pause off, in the settings panel of the viewer |
| Keyboard and mouse of a newly built port unit don't work, or react slowly | Its keyboard chip (CH9329) still runs at 9600 baud. Set it up once under Settings, Developer. Without the web page: stop dezkvmd, run `./configure_chip.sh /dev/ttyUSB0`, then start it again |
| A keyboard chip has wrong settings or doesn't answer any more | Settings, Developer can bring back its factory settings, and shows how to do that by hand. Read the warnings there first |

To list the port units and their parts, stop dezkvmd first because it uses the same
devices:

```bash
sudo systemctl stop dezkvmd
sudo ./dezkvmd -mode=debug -tool=list-usbkvm
sudo systemctl start dezkvmd
```
