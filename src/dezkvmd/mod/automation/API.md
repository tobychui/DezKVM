# REST API for scripts

With this API your own programs use the computers behind a DezKVM: they take
screenshots, wait until a picture appears, type, click, copy files, write disk
images and press the power button. No AI agent is needed.

- Address: `https://<your KVM>:9000/api/automation/v1`
- [openapi.json](openapi.json) describes the same for programs. DezKVM serves
  it at `/api/automation/v1/openapi.json`, together with this file (`API.md`)
  and the Python library (`dezkvm.py`). These three need no key.

## Start

1. Open the page **API keys** in DezKVM and add one. Choose what it may do on
   which port. The key is shown only once.
2. Try it. The dialog with the new key shows this command with your address,
   your key and the pin of your KVM:

   ```sh
   curl -k --pinnedpubkey "sha256//..." \
     -H "Authorization: Bearer dezkvm_..." \
     https://192.168.0.20:9000/api/automation/v1/ports
   ```

DezKVM makes its own certificate, which other programs do not trust. The pin
says which one is right, so nobody can pretend to be your KVM and get the key.
It stays the same when DezKVM renews the certificate. Behind a reverse proxy
with a trusted certificate you need neither `-k` nor the pin.

The other examples here leave this out. They use:

```sh
api() { # method, path, more for curl
  method=$1 path=$2; shift 2
  curl -sS -k --pinnedpubkey "$PIN" -H "Authorization: Bearer $KEY" \
    -X "$method" "https://192.168.0.20:9000/api/automation/v1$path" "$@"
}
```

### Python

`dezkvm.py` is one file without dependencies, for Python 3.8 or newer. Put it
next to your script.

```python
from dezkvm import DezKVM

kvm = DezKVM("https://192.168.0.20:9000", "dezkvm_...", pin="sha256//...")
pc = kvm.port("KVM Port 1")

if not pc.is_on and pc.has("power"):       # a small PC may have no power cable
    pc.power("press")
pc.wait_for("login.png", timeout=120)      # a small picture you cut out before
pc.type("my password\n")
pc.click_on("start-button.png")
pc.screenshot("result.jpg")

pc.connect_drive("kvm")                    # the USB drive of the port
pc.upload("driver.zip", "/driver.zip", replace=True)
pc.connect_drive("computer")
```

It sends large files in parts, goes on after a lost connection and compares
the checksum. `help(dezkvm)` shows everything it can do.

## General

**Permissions.** A key has them per port, as on the page: `see`, `input`
(keyboard and mouse), `files` (the USB drive) and `power` (power buttons, disk
images and the image library). A key can never do more than the user who made
it, and ends with that user. Nobody is asked before a script presses a power
button or writes an image.

**Ports** are named by their name or their ID: `/ports/KVM%20Port%201` or
`/ports/11a7c9ad-...`. The ID stays the same when somebody renames the port.

**A person comes first.** When a person takes over the keyboard and mouse of a
computer that a script or an agent is using, the script stops in the middle and
gets the code `paused` for everything on that port, until a person lets agents
and scripts continue. `GET /ports/{port}` still works and shows `paused_by`.

**Requests** have JSON as body, except for files and pictures. Unknown fields
and parameters are refused, so a typing mistake does not go unnoticed.

**Errors** have a sentence for people and a code for programs:

```json
{"error": "there is no port \"PC 9\", or you may not use it. Ports: KVM Port 1", "code": "not_found"}
```

| Code | Status | Meaning |
| --- | --- | --- |
| `bad_request` | 400 | The request makes no sense, change it |
| `unauthorized` | 401 | The key is missing, wrong or was removed |
| `forbidden` | 403 | The key does not have this permission |
| `not_found` | 404 | No such port, file, image, job or upload |
| `exists` | 409 | The file or image exists already, use `replace` |
| `paused` | 409 | A person took over this computer |
| `busy` | 409 | Somebody else is using it, try again after `Retry-After` seconds |
| `drive_not_here` | 409 | The USB drive is with the computer, or not plugged in |
| `not_connected` | 409 | The settings of the port say that this part has no cable, so trying again does not help |
| `wrong_part` | 409 | This part of an upload does not fit, `received_bytes` says where to go on |
| `failed` | 500 | It did not work, the text says why |
| `unavailable` | 503 | The capture card, keyboard chip or power board does not answer right now |

**Waiting.** No request takes longer than about a minute, because many proxies
end it then. To wait longer, ask again.

**Everything is written down** in the activity log of DezKVM with the name of
the key. Typed text is not, only how long it was.

**Web pages** of other addresses cannot use this API, browsers do not send
their requests here.

## The key

### GET /key

Which key this is: `{"name": "Nightly backup", "user": "anna", "host": "My KVM"}`

## Ports

### GET /ports

All ports that the key may see, in `ports`. The fields are those of a port:

### GET /ports/{port}

```json
{
  "id": "11a7c9ad-613f-4f75-890f-559c941749f4",
  "name": "KVM Port 1",
  "state": "ready",
  "picture": "ok",
  "power_light": "on",
  "usb_drive": "kvm",
  "keyboard_layout": "English (US)",
  "computer": "Windows",
  "in_use_by": "anna",
  "may": ["see", "input", "files", "power"]
}
```

| Field | |
| --- | --- |
| `state` | of the port unit, not of the computer: `ready`, `starting`, `limited` (a part does not work, see `problems`), `failed`, `disconnected` |
| `picture` | `ok`, `none` (no signal, or a black screen) or `unknown` |
| `power_light` | `on`, `off` or `unknown`. It is also `off` when its cable is missing and nobody has switched it off in the settings, so look at `picture` too before you press a power button. It blinks on many computers that sleep |
| `usb_drive` | who has it: `kvm`, `computer`, `none` or `unknown` |
| `usb_drive_busy` | what the KVM is doing with the drive, if anything |
| `in_use_by`, `paused_by` | who has keyboard and mouse, and who took over. Only there if somebody did |
| `not_connected` | parts that the computer has no cable for: `video`, `keyboard` (and mouse), `sound`, `drive` or `power` (buttons and light). Only there if somebody switched one off, see below |
| `may` | what this key may do here |

**Parts that are not connected.** A small PC often has no pins for the power
buttons. An admin can switch off such a part in the settings of the port. Then
it is in `not_connected`, and everything that needs it is refused with the code
`not_connected` instead of doing nothing. DezKVM cannot find out by itself
whether the cable of the power buttons is there. In Python: `pc.has("power")`.

## Screen

Needs `see`.

### GET /ports/{port}/screen

The screen as a JPEG file in full size, just as the capture card sends it.

| Parameter | |
| --- | --- |
| `x`, `y`, `width`, `height` | only this part, in pixels |
| `format` | `jpeg` (default) or `png` |

```sh
api GET /ports/KVM%20Port%201/screen -o screen.jpg
api GET "/ports/KVM%20Port%201/screen?x=700&y=500&width=120&height=40&format=png" -o button.png
```

### GET /ports/{port}/screen/wait

Waits until something happens on the screen and tells whether it did:
`{"change": true, "seconds": 3.2}` or `{"still": false, "seconds": 30.0}`

| Parameter | |
| --- | --- |
| `until` | `change` (default): the screen differs from the last whole screenshot that this key took, from the last change that it waited for, or from now if there was none. `still`: nothing has moved for 2 seconds. A blinking cursor or a clock does not count |
| `seconds` | how long to wait at most, 0 to 60, default 30 |

### POST /ports/{port}/screen/find

Looks for a small picture on the screen, for example of a button or a line of
text. The body is a PNG or JPEG file of up to 8 MB.

| Parameter | |
| --- | --- |
| `seconds` | how long to wait for it, 0 to 60. The default 0 looks once |
| `gone` | `true` waits until it is not there any more |
| `match` | how similar it has to be, 0.5 to 1, default 0.8 |
| `x`, `y`, `width`, `height` | look only in this part of the screen, which is faster |

```sh
api POST "/ports/KVM%20Port%201/screen/find?seconds=30" --data-binary @button.png
```

```json
{
  "found": true,
  "seconds": 4.31,
  "place": {"x": 700, "y": 500, "width": 120, "height": 40, "match": 0.98},
  "center": {"x": 760, "y": 520}
}
```

`center` is where to click. If it was not found, `best` is the most similar
place, which helps to choose `match`.

How to get good results:

- Cut the picture out of a screenshot of this API (`x`, `y`, `width`, `height`
  and `format=png`), not out of one that the computer took itself.
- Take what is always the same: a word or an icon, with little around it. It
  needs at least 6 x 6 pixels and some contrast.
- The size has to be the same. After changing the resolution or the scaling of
  the computer, make new pictures.
- A mouse pointer on top of it can be enough to miss it. Move the mouse away
  before (`{"action": "move", "x": 0, "y": 0}`).
- Colours count: a red light does not match a green one, a grey button not an
  active one.

## Keyboard and mouse

Need `input`.

### POST /ports/{port}/mouse

`x` and `y` are pixels of the whole screenshot.

| Field | |
| --- | --- |
| `action` | `move`, `click`, `double_click`, `drag` or `scroll` |
| `x`, `y` | where |
| `to_x`, `to_y` | for `drag`: where to let go |
| `button` | `left` (default), `right` or `middle` |
| `direction`, `amount` | for `scroll`: `down` (default) or `up`, and steps of the wheel, default 3 |

```sh
api POST /ports/KVM%20Port%201/mouse -d '{"action": "click", "x": 760, "y": 520}'
```

This and most other changes answer with what was done, as it is in the activity
log: `{"done": "Clicked at 760, 520"}`

### POST /ports/{port}/type

Types a text of up to 3000 characters. A line break presses Enter. It answers
when everything is typed, about 50 characters per second.

```sh
api POST /ports/KVM%20Port%201/type -d '{"text": "ipconfig /all\n"}'
```

The keyboard layout in the settings of the port has to be the one that the
computer uses. For long texts, a file on the USB drive is faster.

### POST /ports/{port}/keys

| Field | |
| --- | --- |
| `keys` | a key or a combination: `Enter`, `Esc`, `F2`, `PageDown`, `Win+R`, `Ctrl+Alt+Delete` |
| `times` | how often, 1 to 50, default 1 |
| `repeat_seconds` | press it again and again for this long, up to 30 seconds, to catch the moment when a computer looks for a BIOS key |

## Power

Needs `power`.

### POST /ports/{port}/power

| `action` | |
| --- | --- |
| `press` | a short press on the power button: switches on, or asks to shut down |
| `hold` | holds the power button for 6 seconds, which switches off at once |
| `reset` | presses the reset button, which restarts at once |

```sh
api POST /ports/KVM%20Port%201/power -d '{"action": "press"}'
```

## USB drive

Need `files`. The files can only be used while the drive is with the KVM.

### POST /ports/{port}/drive

`{"to": "kvm"}` or `{"to": "computer"}` connects the USB drive to that side.
Let the computer eject the drive before you take it away.

### GET /ports/{port}/files

Lists the folder in the parameter `path`, the top one if it is left out.
`more` is true if there are more than 10000 entries.

```json
{"path": "/logs", "entries": [{"name": "setup.txt", "size_bytes": 812, "modified": "2026-12-28T10:15:00Z"}], "more": false}
```

Folders have `"folder": true`.

### DELETE /ports/{port}/files

Deletes the file or folder in the parameter `path`, with everything in it.

### GET /ports/{port}/files/content

Sends the file in the parameter `path`. `Range` works, so a download can go on
where it was interrupted.

### PUT /ports/{port}/files/content

Writes the body to the file in the parameter `path`. Folders are made as
needed. `replace=true` writes over an existing file. The request needs a
`Content-Length`. The answer has the SHA-256 of what is on the drive now.

```sh
api PUT "/ports/KVM%20Port%201/files/content?path=/driver.zip" -T driver.zip
```

If the connection breaks, nothing is left of the file. Behind a proxy that
limits requests (Cloudflare: 100 MB), use an [upload in parts](#uploads-in-parts).

### POST /ports/{port}/files/folder

`{"path": "/new/folder"}` makes a folder, and those that lead to it.

### POST /ports/{port}/files/move

`{"from": "/a.txt", "to": "/logs/b.txt"}` moves or renames a file or folder. It
never replaces one.

### POST /copies

Starts copying files from the USB drive of one port to that of another one, and
answers with a [job](#jobs) and the status 202. Needs `files` on both.

| Field | |
| --- | --- |
| `from`, `to` | the ports |
| `paths` | list of files and folders |
| `folder` | where to put them, the top one by default |
| `existing` | what to do with files that exist there: `skip` (default), `replace` or `keep` both |
| `hand_over` | `true` connects the other drive to its computer when the copy is complete |

## Disk images

Need `power`, except for the list.

### GET /images

The image library: `{"images": [{"name": "debian.iso", "size_bytes": 661651456}]}`

### PUT /images/{name}

Adds the body as an image, `.iso` or `.img`. `replace=true` writes over an
existing one.

### DELETE /images/{name}

Deletes an image of the library.

### POST /ports/{port}/image

`{"image": "debian.iso"}` **erases the USB drive** of the port and writes the
image to it. Answers with a [job](#jobs) and the status 202.

## Uploads in parts

For large files, and for connections that break. They need `files`, or `power`
for the image library. The Python library does all of this by itself.

### POST /uploads

Starts an upload and answers with its state and the status 201.

```sh
api POST /uploads -d '{"port": "KVM Port 1", "path": "/big.bin", "size_bytes": 5000000000}'
api POST /uploads -d '{"image": "windows.iso", "size_bytes": 5000000000, "replace": true}'
```

```json
{"id": "11a7c9ad-....7f3c...", "name": "big.bin", "size_bytes": 5000000000, "received_bytes": 0, "until": "2027-01-04T10:15:00Z", "done": false}
```

It is deleted at `until` if nothing more comes.

### PUT /uploads/{id}

Takes a part. The parameter `from` says at which byte of the file it starts:
at `received_bytes`, or at an earlier multiple of 1 MiB. DezKVM keeps whole
pieces of 1 MiB, so go on at the `received_bytes` of the answer.

### GET /uploads/{id}

The state, for example after the connection was lost.

### POST /uploads/{id}/finish

Checks the file and puts it into its place. The status 200 means that it is
there, `done` is true and `sha256` can be compared. With 202 the check still
goes on: send the same request again.

### DELETE /uploads/{id}

Ends the upload and deletes what has arrived.

## Jobs

Copies and image writes take a while. They go on without the script.

### GET /jobs

All jobs on the ports that the key may see, the newest first, in `jobs`.

### GET /jobs/{id}

```json
{"id": "17", "kind": "copy", "title": "logs", "ports": ["KVM Port 1", "KVM Port 2"], "port_ids": ["11a7...", "52c0..."],
 "state": "running", "step": "writing", "percent": 41.5, "seconds_left": 12}
```

`state` is `waiting`, `running`, `done`, `failed` or `cancelled`. `message` says
why it failed, `problems` lists files that could not be copied. With
`seconds=30` (up to 60) it answers when the job is over, but not later than
that.

### DELETE /jobs/{id}

Cancels a job. Needs `files` for a copy and `power` for an image, on all of its
ports.

## Events

### GET /events

One answer that does not end and tells at once what happens
([Server-Sent Events](https://developer.mozilla.org/docs/Web/API/Server-sent_events)).
The parameter `types` limits it to some types (`types=power_on,power_off`),
`port` to one port.

```sh
api GET /events -N
```

```text
event: hello
data: {"type": "hello", "ports": [...], "jobs": [...]}

event: power_on
id: 12
data: {"id": 12, "time": "2026-12-28T10:15:00.123Z", "type": "power_on", "port": {"id": "11a7...", "name": "KVM Port 1", ...}}
```

`hello` is always the first one and has the state of everything. After the
connection was lost, connect again: events in between are not repeated, but
`hello` has their result.

| Type | |
| --- | --- |
| `power_on`, `power_off` | a computer was switched on or off. The light has to stay like this for 3 seconds, so a computer that sleeps with a blinking light does not count. They need the cable of the power light, and never come for a port with `power` in `not_connected` |
| `port` | anything about a port changed, `port` is its new state |
| `port_removed` | a port unit was removed from DezKVM |
| `job_started`, `job_ended` | `job` is the [job](#jobs). Its `state` says how it ended |

In Python: `for event in kvm.events(["power_off"]): ...`

## Webhooks

Instead of listening, let DezKVM call an address of yours, for example of Home
Assistant, n8n or your own program. An admin adds it in the settings, under
Integrations. There is no API for that.

DezKVM sends a `POST` with the same JSON as in the event stream, and with
`host`, the name of this KVM. The type is also in the header `X-DezKVM-Event`.
The button “Test” sends the type `test`.

Answer with a status of 200 to 299 within 10 seconds. After a network error or
a status of 408, 429 or 500 and higher, DezKVM tries again after 5 seconds, 30
seconds and 2 minutes. Redirects are not followed.

**Signature.** The header `X-DezKVM-Signature` is `sha256=` and the HMAC-SHA256
of the body in hexadecimal digits, with the secret that is shown when the
webhook is added. Check it if others can reach the address, too. In Python:

```python
from dezkvm import check_signature

if not check_signature(SECRET, request_body, request_headers["X-DezKVM-Signature"]):
    ...  # it is not from DezKVM
```
