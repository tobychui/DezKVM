![title](img/README/title.png)

# DezKVM — The DIY Multi-Port IP-KVM

DezKVM is an open-source, ultra-low-cost multi-port IP-KVM designed to run on standard Linux systems.

Instead of using HDMI to CSI adapter or proprietary capture hardware, DezKVM uses fully USB-based components supported by upstream Linux drivers (V4L2 and ALSA). This means the system runs on common embedded platforms such as SBCs and mini PCs without requiring any kernel patches or vendor drivers.

![Overview page](img/screenshots/overview-dashboard.png)

The goal of DezKVM is simple:

**Make scalable IP-KVM infrastructure affordable, hackable, and easy to build using commodity hardware.**



> [!WARNING]
> This project is in its very early stage and not production ready. Use with your own risk. 



If you are looking for a KVM over USB or USB-KVM device, visit [DezKVM Go](https://github.com/tobychui/DezKVM-Go) Project.

## Why DezKVM Exists

Existing DIY solutions significantly reduce cost compare to commercial solutions, but many still rely on custom kernels, specific SBC provided IO, or tightly coupled hardware platforms. 

**DezKVM takes a different approach.** 

Instead of reinventing drivers or hardware stacks, DezKVM builds entirely on top of standard USB devices already supported by Linux:

- USB Video - handled by upstream **V4L2**
- USB Audio - handled by **ALSA**
- USB HID - physical, off-the-shelf **UART to HID ASIC**
- USB ATX - communicate to host software using **USB CDC**
- All connected using a standard USB 2.0 hub

Because of this design philosophy:

- No custom kernel patches / proprietary drivers
- Works on most Linux SBCs and mini PCs (as host)
- High compatibility on different (remote) computers
- Easy multi-port scaling


## Features

DezKVM is run from the web page served by `dezkvmd`, the daemon on the host computer.

**Remote control**
- MJPEG or WebRTC (H.264) video with sound, chosen per port
- Keyboard and mouse, on-screen keyboard, shortcuts such as Ctrl+Alt+Del, and a "magic key" for combinations your own computer would take
- Type pasted text on the remote computer, and copy text off its screen with OCR
- Screenshots and video recording
- ATX power and reset buttons with power and disk lights, and Wake-on-LAN

**USB drive and images**
- Switch each port's USB drive between the KVM and the remote computer
- Browse, upload, download and format it from the browser
- Keep disk images in the image library and write them to a drive

**Managing many computers**
- Overview of all ports, multi-view, and active sessions
- Users with per-port permissions, and activity logs
- CPU, memory, network and temperature history of the host
- Terminal on the host, or over SSH to other computers

**Automation**
- [REST API](src/dezkvmd/mod/automation/API.md) with a [Python library](src/dezkvmd/mod/automation/dezkvm.py)
- Webhooks, for example to Home Assistant or n8n
- MCP server, so AI agents such as Claude Code can see and operate the computers

## Screenshots

### Ports and multi-view

<table>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/kvm-ports-list.png" alt="All KVM ports and their state" width="100%"><br><sub>All KVM ports and their state</sub></td>
<td width="50%" valign="top"><img src="img/screenshots/multi-view-2col.png" alt="Multi-view" width="100%"><br><sub>Multi-view</sub></td>
</tr>
</table>

### Viewer

![Viewer](img/screenshots/viewer-fullscreen.png)

<table>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/viewer-port-panel.png" alt="Port status, power buttons and Wake-on-LAN" width="100%"><br><sub>Port status, power buttons and Wake-on-LAN</sub></td>
<td width="50%" valign="top"><img src="img/screenshots/viewer-settings.png" alt="Video settings, on-screen keyboard and capture" width="100%"><br><sub>Video settings, on-screen keyboard and capture</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/usb-file-manager.png" alt="Files on the USB drive" width="100%"><br><sub>Files on the USB drive</sub></td>
<td width="50%" valign="top"><img src="img/screenshots/ssh-terminal.png" alt="Terminal on the host or over SSH" width="100%"><br><sub>Terminal on the host or over SSH</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/viewer-host-stats.png" alt="Host statistics inside the viewer" width="100%"><br><sub>Host statistics inside the viewer</sub></td>
</tr>
</table>

### Host management

<table>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/system-health.png" alt="System health" width="100%"><br><sub>System health</sub></td>
<td width="50%" valign="top"><img src="img/screenshots/activity-logs.png" alt="Activity logs" width="100%"><br><sub>Activity logs</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><img src="img/screenshots/settings-hardware.png" alt="Port units and video encoders" width="100%"><br><sub>Port units and video encoders</sub></td>
</tr>
</table>

## Comparison

| Feature                     | DezKVM                 | PiKVM                           | JetKVM          | GL.iNet KVM       |
| --------------------------- | ---------------------- | ------------------------------- | --------------- | --------------- |
| Open Source                 | ✅ Fully                | ✅ Mostly                        | ⚠️ Partial       | ❌ No            |
| DIY Friendly                | ✅ Yes                  | ✅ Mostly (v1 & v2)              | ❌ No            | ❌ No            |
| Multi-Port Support          | ✅ Scale using USB hubs | ⚠️ Expensive KVM Switch required | ❌ Single Target | ❌ Single Target |
| Multi-View Support          | ✅ Yes                  | ⚠️ Require switching             | ❌ No            | ❌ No            |
| Hardware Lock-in            | ❌ None                 | ⚠️ Raspberry Pi                  | ✅ Vendor HW     | ✅ Vendor HW     |
| Uses Standard Linux Drivers | ✅ Yes                  | ⚠️ Partial                       | ❌ Custom Stack  | ❌ Proprietary   |
| Custom Kernel Required      | ❌ No                   | ⚠️ Sometimes                     | ✅ Yes           | ✅ Yes           |
| Cost per Remote             | ⭐ Very Low             | Medium                          | High            | High            |
| Offline Operation           | ✅ Yes                  | ✅ Yes                           | ✅ Yes           | ✅ Yes           |
| Hackable / Extendable       | ✅ High                 | Medium                          | Low             | Very Low        |

"No custom kernel" is true for the default MJPEG mode. Hardware H.264 encoding for WebRTC needs the board maker's kernel on Rockchip, and an experimental driver and Armbian on Allwinner (see [Supported platforms](#supported-platforms)).


## Getting Started

### What you need

- An ARM or x86 computer running Linux with systemd. Debian, Ubuntu, Armbian and most board vendor images work with the installer as they are.
- About 2 GB of free space and an internet connection for the build.
- Go 1.25 or newer. The version in `apt` is often too old, get it from [go.dev/dl](https://go.dev/dl/).
- One or more DezKVM port units on USB, see [Hardware](#hardware).

> [!IMPORTANT]
> `dezkvmd` needs port units running the [`usbkvm_fw_v2`](hardware/DezKVM%20Production/firmware/usbkvm_fw_v2) firmware. Port units still on the older `usbkvm_fw` have to be flashed with it first, as the old protocol no longer works.

### Install

```bash
git clone --depth 1 https://github.com/tobychui/DezKVM.git
cd DezKVM/src/dezkvmd
sudo ./install_service.sh
```

The installer adds the missing packages, builds `dezkvmd`, offers the hardware video encoder of your board, and sets up two systemd services that start with the host:

| Service | Runs as | Does |
|---|---|---|
| `dezkvmd` | user `dezkvm` | Web page, video, keyboard, mouse, power buttons |
| `dezkvmd-helper` | root | Mounts and formats the USB drives of port units, restarts the host |

Run `sudo ./install_service.sh --dry-run` first if you want to see what it would change.

Then open `https://<address of the host>:9000`. The browser warns about the self-signed certificate. **Create the first user right away**: that user becomes the admin, and until then anyone who can reach the page can create it.

To update, run `git pull` and the installer again. To remove the services, run `sudo ./uninstall_service.sh`.

See the [dezkvmd README](src/dezkvmd/README.md) for platform notes, installer options, building on another computer, password reset and troubleshooting.

### Supported platforms

MJPEG, the default, needs no encoder and works on all of these. It needs a fast network, up to about 90 Mbit/s at 1080p. WebRTC sends H.264 at 0.5 to 50 Mbit/s and works best with a hardware encoder:

| Platform | WebRTC hardware encoder | State |
|---|---|---|
| Rockchip RK3528, RK3566, RK3568, RK3576, RK3588 | Rockchip MPP |  |
| Allwinner H616, H618 | Cedrus, driver in this repository | Experimental |
| Allwinner H3, H2+ | Cedrus, driver in this repository | Experimental |
| Intel with integrated graphics | Quick Sync (VA-API) | To be tested |
| Raspberry Pi up to Pi 4 | V4L2 M2M | To be tested |
| Everything else | None, encodes on the CPU | As fast as the CPU allows |

> [!CAUTION]
> The Allwinner encoder driver is experimental. A bug in it can crash the board or damage files, so back up the SD card first. Note that `install_service.sh -y` also installs it, add `--no-encoder` to skip it.

### Hardware

To build your own port units, see the [hardware guide](hardware/README.md).

## License

DezKVM
Copyright (C) 2025 Toby Chui

DezKVM is free software; You can redistribute it and/or modify it under the terms of:
  - the GNU Affero General Public License version 3 as published by the Free Software Foundation.
You don't have to do anything special to accept the license and you don’t have to notify anyone which that you have made that decision.

DezKVM is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY;
without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.
See your chosen license for more details.

You should have received a copy of both licenses along with DezKVM.
If not, see <http://www.gnu.org/licenses/>.

**Note: There will be no support if you are using 3rd party parts or systems. If you are creating a new issue, make sure you are using the official implementation here with the recommended hardware and software setups**



