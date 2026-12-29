"""Control the computers behind a DezKVM from Python.

One file without dependencies, for Python 3.8 or newer. Copy it next to your
script.

    from dezkvm import DezKVM

    kvm = DezKVM("https://192.168.0.20:9000", "dezkvm_...", pin="sha256//...")
    pc = kvm.port("KVM Port 1")
    pc.press("Win+R")
    pc.type("notepad\\n")
    pc.wait_until_still()
    pc.screenshot("notepad.jpg")

API keys are made in DezKVM on the page "API keys". What everything does, and
what can go wrong, is in the reference: mod/automation/API.md of DezKVM.

DezKVM makes its own certificate, which Python does not trust. Choose one:

    pin="sha256//..."   accepts only this host. DezKVM shows the pin together
                        with a new API key, it is the same as for curl
    verify="ca.pem"     a file with certificates that are trusted
    verify=False        accepts everything, for a first try
"""

import base64
import hashlib
import hmac
import http.client
import io
import json
import os
import ssl
import time
import urllib.parse

__all__ = ["DezKVM", "Port", "Job", "Error", "PictureNotFound", "check_signature"]

# Proxies like Cloudflare allow 100 MB per request
PART = 32 << 20
PIECE = 256 << 10


class Error(Exception):
    """DezKVM could not do it. code is one of those in the reference, such as
    "paused", "busy" or "drive_not_here", or "connection" if there was no
    answer."""

    def __init__(self, message, code="failed", status=0, received=None):
        super().__init__(message)
        self.code = code
        self.status = status
        self.received = received


class PictureNotFound(Error):
    """The picture did not appear in time. best is the most similar place."""

    def __init__(self, message, best):
        super().__init__(message, "picture_not_found")
        self.best = best


def check_signature(secret, body, signature):
    """Tells whether a webhook comes from DezKVM. body are the bytes of the
    request, signature is its header X-DezKVM-Signature."""
    want = "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(want, signature or "")


class DezKVM:
    """A KVM host.

    busy_wait is how many seconds to go on trying while somebody else uses the
    keyboard, mouse or USB drive."""

    def __init__(self, address, key, verify=True, pin=None, timeout=90, busy_wait=0):
        parts = urllib.parse.urlsplit(address if "://" in address else "https://" + address)
        if parts.scheme not in ("http", "https") or not parts.hostname:
            raise ValueError("the address has to look like https://192.168.0.20:9000")
        self._host, self._port = parts.hostname, parts.port
        self._base = parts.path.rstrip("/") + "/api/automation/v1"
        self._key, self._timeout, self.busy_wait = key, timeout, busy_wait
        self._pin = pin
        self._tls = None
        if parts.scheme == "https":
            self._tls = ssl.create_default_context(cafile=verify if isinstance(verify, (str, os.PathLike)) else None)
            if verify is False or pin:
                self._tls.check_hostname = False
                self._tls.verify_mode = ssl.CERT_NONE
        elif pin:
            raise ValueError("a pin needs https")

    # ---- What there is ----

    def about(self):
        """Returns the name of the key, its owner and the host."""
        return self._json("GET", "/key")

    def ports(self):
        """Lists the ports that the key may see."""
        return [Port(self, p) for p in self._json("GET", "/ports")["ports"]]

    def port(self, name=None):
        """Returns a port by name or ID. Without a name there must be only one."""
        if name is None:
            ports = self.ports()
            if len(ports) != 1:
                raise Error("say which port: " + ", ".join(p.name for p in ports), "bad_request")
            return ports[0]
        return Port(self, self._json("GET", "/ports/" + _quote(name)))

    # ---- Image library ----

    def images(self):
        """Lists the disk images: [{"name", "size_bytes"}]."""
        return self._json("GET", "/images")["images"]

    def add_image(self, source, name=None, replace=False, progress=None):
        """Adds a disk image from a file on this computer to the library."""
        name = name or os.path.basename(source)
        return self._upload(source, {"image": name, "replace": replace}, progress)

    def delete_image(self, name):
        self._json("DELETE", "/images/" + _quote(name))

    # ---- Copies and image writes ----

    def copy(self, source, paths, target, folder="/", existing="skip", hand_over=False):
        """Starts copying files from the USB drive of one port to that of
        another one and returns a Job. existing can be skip, replace or keep."""
        return Job(self, self._json("POST", "/copies", {
            "from": _id(source), "to": _id(target), "paths": [paths] if isinstance(paths, str) else list(paths),
            "folder": folder, "existing": existing, "hand_over": hand_over}))

    def jobs(self):
        return [Job(self, j) for j in self._json("GET", "/jobs")["jobs"]]

    # ---- Events ----

    def events(self, types=(), port=None, reconnect=True):
        """Yields what happens, as dictionaries with a "type". The first one is
        "hello" with the state of all ports and jobs. It comes again after the
        connection was lost, because events may be missing then."""
        query = {}
        if types:
            query["types"] = types if isinstance(types, str) else ",".join(types)
        if port is not None:
            query["port"] = _id(port)
        pause = 1
        while True:
            try:
                connection, answer = self._send("GET", "/events", query)
                try:
                    data = []
                    while True:
                        line = answer.readline().decode("utf-8")
                        if not line:
                            break
                        line = line.rstrip("\r\n")
                        if line.startswith("data:"):
                            data.append(line[5:].lstrip(" "))
                        elif not line and data:
                            pause = 1
                            yield json.loads("\n".join(data))
                            data = []
                finally:
                    connection.close()
            except Error as e:
                if not reconnect or e.code not in ("connection", "unavailable") and e.status < 502:
                    raise
            except (OSError, http.client.HTTPException) as e:
                if not reconnect:
                    raise Error("the connection was lost: %s" % e, "connection") from e
            if not reconnect:
                return
            time.sleep(pause)
            pause = min(pause * 2, 30)

    # ---- Requests ----

    def _connect(self):
        if self._tls is None:
            return http.client.HTTPConnection(self._host, self._port, timeout=self._timeout, blocksize=PIECE)
        connection = http.client.HTTPSConnection(self._host, self._port, timeout=self._timeout, blocksize=PIECE, context=self._tls)
        connection.connect()
        if self._pin:  # before the key is sent
            found = "sha256//" + base64.b64encode(hashlib.sha256(_public_key(connection.sock.getpeercert(True))).digest()).decode()
            if found != self._pin:
                connection.close()
                raise Error("this is another host, or its certificate was replaced. Its pin is " + found, "certificate")
        return connection

    def _send(self, method, path, query=None, body=None, headers=None):
        """Sends a request and returns the answer to be read. Errors of
        DezKVM are raised."""
        if query:
            path += "?" + urllib.parse.urlencode(query)
        connection = None
        try:
            connection = self._connect()
            try:
                connection.request(method, self._base + path, body, dict(headers or {}, Authorization="Bearer " + self._key))
            except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
                pass  # DezKVM did not want all of the file, it may have said why
            answer = connection.getresponse()
            if answer.status < 300:
                return connection, answer
            raw = answer.read()
        except ssl.SSLCertVerificationError as e:
            raise Error("the certificate of DezKVM is not trusted, see pin and verify: %s" % e, "certificate") from e
        except (OSError, http.client.HTTPException) as e:
            if connection:
                connection.close()
            raise Error("no answer from DezKVM: %s" % (e or type(e).__name__), "connection") from e
        connection.close()
        try:
            problem = json.loads(raw)
            message, code = problem["error"], problem.get("code", "failed")
        except (ValueError, KeyError, TypeError):  # from a proxy
            problem, message, code = {}, "the answer was %d %s" % (answer.status, answer.reason), "unavailable"
        raise Error(message, code, answer.status, problem.get("received_bytes"))

    def _bytes(self, method, path, query=None, body=None, headers=None):
        until = time.monotonic() + self.busy_wait
        while True:
            try:
                connection, answer = self._send(method, path, query, body, headers)
                break
            except Error as e:
                if e.code != "busy" or time.monotonic() >= until:
                    raise
            time.sleep(1)
        try:
            return answer.read()
        except (OSError, http.client.HTTPException) as e:
            raise Error("the connection was lost: %s" % e, "connection") from e
        finally:
            connection.close()

    def _json(self, method, path, body=None, query=None):
        headers = {}
        if body is not None:
            body, headers = json.dumps(body).encode(), {"Content-Type": "application/json"}
        return json.loads(self._bytes(method, path, query, body, headers))

    # ---- Uploads ----

    def _upload(self, source, target, progress):
        """Sends a file in parts, goes on after a lost connection, and compares
        the checksum at the end."""
        with open(source, "rb") as file:
            size = os.fstat(file.fileno()).st_size
            upload = self._json("POST", "/uploads", dict(target, size_bytes=size))
            where = "/uploads/" + _quote(upload["id"])
            try:
                return self._send_parts(file, size, where, progress)
            except Error as e:
                if e.code != "connection":  # otherwise it is deleted after some days
                    try:
                        self._json("DELETE", where)
                    except Error:
                        pass
                raise

    def _send_parts(self, file, size, where, progress):
        have, failed = 0, 0
        while True:
            try:
                while have < size:
                    file.seek(have)
                    length = min(PART, size - have)
                    part = _Part(file, length, have, size, progress)
                    before, have = have, json.loads(self._bytes("PUT", where, {"from": have}, part, {
                        "Content-Length": str(length), "Content-Type": "application/octet-stream"}))["received_bytes"]
                    if have > before:
                        failed = 0
                result = self._json("POST", where + "/finish")
                while not result["done"]:  # large files take a while to check
                    result = self._json("POST", where + "/finish")
                break
            except Error as e:
                failed += 1
                if e.code not in ("connection", "unavailable", "wrong_part", "busy", "drive_not_here") and e.status < 502 or failed > 6:
                    raise
                time.sleep(min(2 ** failed, 30) if e.code != "wrong_part" else 0)
                try:
                    have = self._json("GET", where)["received_bytes"]
                except Error as again:
                    if again.code not in ("connection", "unavailable", "drive_not_here", "busy"):
                        raise
        file.seek(0)
        digest = hashlib.sha256()
        for piece in iter(lambda: file.read(1 << 20), b""):
            digest.update(piece)
        if digest.hexdigest() != result["sha256"]:
            raise Error("the file on DezKVM is not the same, was it changed during the upload?", "failed")
        return result


class _Part:
    """The part of a file that one request sends."""

    def __init__(self, file, length, start, size, progress):
        self.file, self.left, self.done, self.size, self.progress = file, length, start, size, progress

    def read(self, n=-1):
        n = self.left if n is None or n < 0 else min(n, self.left)
        piece = self.file.read(min(n, PIECE)) if n else b""
        self.left -= len(piece)
        self.done += len(piece)
        if piece and self.progress:
            self.progress(self.done, self.size)
        return piece


class Port:
    """A port with the computer behind it. info has everything DezKVM tells
    about it, as it was when the port was asked for; refresh asks again."""

    def __init__(self, kvm, info):
        self.kvm, self.info = kvm, info
        self.id, self.name = info["id"], info["name"]
        self._path = "/ports/" + _quote(self.id)

    def __repr__(self):
        return "<Port %r>" % self.name

    def refresh(self):
        self.info = self.kvm._json("GET", self._path)
        return self

    @property
    def is_on(self):
        """Whether the computer is on: its power light is on, or it sends a
        picture. The light alone is not enough, because it stays off when its
        cable is not connected to the KVM."""
        info = self.refresh().info
        return info["power_light"] == "on" or info["picture"] == "ok"

    def has(self, part):
        """Whether a part is connected: "video", "keyboard" (and mouse),
        "sound", "drive" or "power". Somebody can say in the settings of the
        port that the computer has no cable for it. Using it then raises an
        Error with the code not_connected."""
        return part not in self.refresh().info.get("not_connected", [])

    # ---- Screen ----

    def screenshot(self, file=None, area=None, format=None):
        """Takes a picture of the screen in full size. Returns the bytes of a
        JPEG or PNG file, or writes them to file. area is (x, y, width,
        height)."""
        if format is None:
            format = "png" if file and str(file).lower().endswith(".png") else "jpeg"
        raw = self.kvm._bytes("GET", self._path + "/screen", dict(_area(area), format=format))
        if file:
            with open(file, "wb") as out:
                out.write(raw)
        return raw

    def wait_for_change(self, timeout=30):
        """Waits until the screen differs from the last screenshot, or from now
        if there was none. Returns False if nothing changed."""
        return self._wait("change", timeout)

    def wait_until_still(self, timeout=30):
        """Waits until nothing has moved for two seconds. Returns False if
        something still moves."""
        return self._wait("still", timeout)

    def _wait(self, until, timeout):
        end = time.monotonic() + timeout
        while True:
            rest = max(end - time.monotonic(), 0)
            if self.kvm._json("GET", self._path + "/screen/wait", query={"until": until, "seconds": min(rest, 50)})[until]:
                return True
            if rest <= 50:
                return False

    def find(self, picture, match=None, area=None):
        """Looks for a small picture on the screen: a PNG or JPEG file, or its
        bytes. Returns the center {"x", "y"}, or None."""
        found = self._find(picture, match, area, False, 0)
        return found.get("center")

    def wait_for(self, picture, timeout=30, match=None, area=None):
        """Waits until the picture appears and returns its center. Raises
        PictureNotFound if it does not."""
        found = self._find(picture, match, area, False, timeout)
        if not found["found"]:
            raise PictureNotFound("%s did not appear on %s within %g seconds" % (_name(picture), self.name, timeout), found.get("best"))
        return found["center"]

    def wait_until_gone(self, picture, timeout=30, match=None, area=None):
        """Waits until the picture is not on the screen. Returns False if it is
        still there."""
        return not self._find(picture, match, area, True, timeout)["found"]

    def click_on(self, picture, timeout=30, match=None, area=None, button="left", double=False):
        """Waits for the picture and clicks into its center."""
        at = self.wait_for(picture, timeout, match, area)
        self.click(at["x"], at["y"], button, double)
        return at

    def _find(self, picture, match, area, gone, timeout):
        if not isinstance(picture, (bytes, bytearray)):
            with open(picture, "rb") as file:
                picture = file.read()
        query = dict(_area(area))
        if match is not None:
            query["match"] = match
        if gone:
            query["gone"] = "true"
        end = time.monotonic() + timeout
        while True:
            rest = max(end - time.monotonic(), 0)
            result = json.loads(self.kvm._bytes("POST", self._path + "/screen/find", dict(query, seconds=min(rest, 50)), bytes(picture),
                                                {"Content-Type": "application/octet-stream"}))
            if result["found"] != gone or rest <= 50:
                return result

    # ---- Mouse and keyboard ----

    def _mouse(self, action, x, y, **more):
        self.kvm._json("POST", self._path + "/mouse", dict(more, action=action, x=int(x), y=int(y)))

    def move(self, x, y):
        """Moves the mouse to a pixel of the full screenshot."""
        self._mouse("move", x, y)

    def click(self, x, y, button="left", double=False):
        self._mouse("double_click" if double else "click", x, y, button=button)

    def drag(self, x, y, to_x, to_y, button="left"):
        self._mouse("drag", x, y, to_x=int(to_x), to_y=int(to_y), button=button)

    def scroll(self, x, y, amount=3, direction="down"):
        self._mouse("scroll", x, y, amount=amount, direction=direction)

    def type(self, text):
        """Types a text. A line break presses Enter. The keyboard layout of the
        port in DezKVM has to be the one of the computer."""
        for start in range(0, len(text), 1000):
            self.kvm._json("POST", self._path + "/type", {"text": text[start:start + 1000]})

    type_text = type

    def press(self, keys, times=1, repeat_seconds=0):
        """Presses a key or a combination, such as "Enter" or "Ctrl+Alt+Delete".
        With repeat_seconds it presses it again and again, for example to get
        into the BIOS."""
        self.kvm._json("POST", self._path + "/keys", {"keys": keys, "times": times, "repeat_seconds": repeat_seconds})

    # ---- Power ----

    def power(self, action="press"):
        """Presses a button of the computer. press switches it on or asks it to
        shut down, hold switches it off at once, reset restarts it at once."""
        self.kvm._json("POST", self._path + "/power", {"action": action})

    # ---- USB drive ----

    def connect_drive(self, to):
        """Connects the USB drive to the "kvm", where files can be used, or to
        the "computer"."""
        self.kvm._json("POST", self._path + "/drive", {"to": to})

    def files(self, folder="/"):
        """Lists a folder: [{"name", "folder", "size_bytes", "modified"}]."""
        return self.kvm._json("GET", self._path + "/files", query={"path": folder})["entries"]

    def upload(self, source, path=None, replace=False, progress=None):
        """Copies a file of any size from this computer to the USB drive.
        progress is called with the sent and all bytes."""
        path = path or "/" + os.path.basename(source)
        return self.kvm._upload(source, {"port": self.id, "path": path, "replace": replace}, progress)

    def write(self, path, content, replace=False):
        """Writes a text or bytes to a file on the USB drive."""
        content = content.encode() if isinstance(content, str) else bytes(content)
        self.kvm._bytes("PUT", self._path + "/files/content", {"path": path, "replace": str(replace).lower()}, io.BytesIO(content), {
            "Content-Length": str(len(content)), "Content-Type": "application/octet-stream"})

    def read(self, path):
        """Returns the bytes of a file on the USB drive."""
        return self.kvm._bytes("GET", self._path + "/files/content", {"path": path})

    def download(self, path, target=None, progress=None):
        """Copies a file of any size from the USB drive to this computer."""
        target = target or os.path.basename(path)
        with open(target, "wb") as file:
            have, size, failed = 0, None, 0
            while size is None or have < size:
                try:
                    connection, answer = self.kvm._send("GET", self._path + "/files/content", {"path": path},
                                                        headers={"Range": "bytes=%d-" % have} if have else None)
                    try:
                        if size is None:
                            size = int(answer.headers["Content-Length"])
                        elif have and answer.status != 206:
                            raise Error("the file changed during the download", "failed")
                        for piece in iter(lambda: answer.read(PIECE), b""):
                            file.write(piece)
                            have += len(piece)
                            failed = 0
                            if progress:
                                progress(have, size)
                        if have < size:
                            raise Error("the connection was lost", "connection")
                    finally:
                        connection.close()
                except (Error, OSError, http.client.HTTPException) as e:
                    failed += 1
                    if isinstance(e, Error) and e.code != "connection" or failed > 5:
                        raise
                    time.sleep(failed)
        return target

    def delete(self, path):
        """Deletes a file, or a folder with everything in it."""
        self.kvm._json("DELETE", self._path + "/files", query={"path": path})

    def make_folder(self, path):
        self.kvm._json("POST", self._path + "/files/folder", {"path": path})

    def rename(self, path, to):
        """Moves or renames a file or folder."""
        self.kvm._json("POST", self._path + "/files/move", {"from": path, "to": to})

    def write_image(self, image):
        """Erases the USB drive and starts writing a disk image of the library
        to it. Returns a Job."""
        return Job(self.kvm, self.kvm._json("POST", self._path + "/image", {"image": image}))


class Job:
    """A copy or an image write. info has everything DezKVM tells about it."""

    def __init__(self, kvm, info):
        self.kvm, self.info = kvm, info
        self.id = info["id"]

    def __repr__(self):
        return "<Job %s %s %s>" % (self.info["kind"], self.info["title"], self.info["state"])

    @property
    def is_over(self):
        return self.info["state"] not in ("waiting", "running")

    def refresh(self, wait=0):
        self.info = self.kvm._json("GET", "/jobs/" + _quote(self.id), query={"seconds": wait})
        return self

    def wait(self, timeout=None, progress=None):
        """Waits for the end and raises an Error if it failed. progress is
        called with the job about every five seconds."""
        end = None if timeout is None else time.monotonic() + timeout
        while not self.is_over:
            rest = 1e9 if end is None else max(end - time.monotonic(), 0)
            self.refresh(min(rest, 5 if progress else 50))
            if progress:
                progress(self)
            if not self.is_over and end is not None and time.monotonic() >= end:
                raise Error("%s did not end within %g seconds" % (self.info["title"], timeout), "timeout")
        if self.info["state"] != "done":
            raise Error("%s: %s" % (self.info["title"], self.info.get("message") or self.info["state"]), "failed")
        return self

    def cancel(self):
        self.kvm._json("DELETE", "/jobs/" + _quote(self.id))


def _public_key(der):
    """Returns the public key of a certificate, the seventh part of it at most
    (RFC 5280, 4.1). It stays the same when DezKVM renews the certificate."""
    def item(at):
        start, length = at + 2, der[at + 1]
        if length & 0x80:
            start, length = start + (length & 0x7F), int.from_bytes(der[start:start + (length & 0x7F)], "big")
        return start, start + length
    at = item(item(0)[0])[0]
    if der[at] == 0xA0:  # the version
        at = item(at)[1]
    for _ in range(5):  # serial number, algorithm, issuer, validity, subject
        at = item(at)[1]
    return der[at:item(at)[1]]


def _quote(name):
    return urllib.parse.quote(str(name), safe="")


def _id(port):
    return port.id if isinstance(port, Port) else port


def _name(picture):
    return "the picture" if isinstance(picture, (bytes, bytearray)) else os.path.basename(picture)


def _area(area):
    return dict(zip(("x", "y", "width", "height"), area)) if area else {}
