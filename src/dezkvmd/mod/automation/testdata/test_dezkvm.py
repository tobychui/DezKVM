"""Uses all of dezkvm.py. TestPython in automation_test.go starts it with the
address, the key, the pin of the certificate and an empty folder."""

import os
import random
import sys
import threading
import urllib.request
import ssl

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
import dezkvm

address, key, pin, folder = sys.argv[1:]


def fails(code, do, *args, **more):
    try:
        do(*args, **more)
    except dezkvm.Error as e:
        assert e.code == code, "%s instead of %s: %s" % (e.code, code, e)
        return e
    raise AssertionError("no error, expected " + code)


# Certificates and keys
fails("certificate", dezkvm.DezKVM(address, key).ports)
fails("certificate", dezkvm.DezKVM(address, key, pin="sha256//" + "A" * 43 + "=").ports)
fails("unauthorized", dezkvm.DezKVM(address, "dezkvm_wrong", verify=False).ports)
fails("connection", dezkvm.DezKVM("http://127.0.0.1:1", key).ports)
kvm = dezkvm.DezKVM(address, key, pin=pin, busy_wait=5)
assert kvm.about()["host"] == "test host"
assert [p.name for p in kvm.ports()] == ["KVM Port 1", "KVM Port 2", "KVM Port 3"]
fails("bad_request", kvm.port)
fails("not_found", kvm.port, "KVM Port 9")
pc = kvm.port("KVM Port 1")
assert pc.is_on
for light, picture, on in (("on", "none", True), ("off", "ok", True), ("off", "none", False), ("unknown", "unknown", False)):
    class Fake:
        def _json(self, *_):
            return {"id": "x", "name": "x", "power_light": light, "picture": picture}
    assert dezkvm.Port(Fake(), Fake()._json()).is_on == on, (light, picture)
assert pc.has("power")
small = kvm.port("KVM Port 3")  # its power buttons are not connected
assert not small.has("power") and small.has("keyboard") and small.is_on
fails("not_connected", small.power)

# Screen
button = os.path.join(folder, "button.png")
pc.screenshot(button, area=(700, 500, 120, 40))
assert open(button, "rb").read(4) == b"\x89PNG"
assert pc.screenshot()[:2] == b"\xff\xd8"
assert pc.find(button) == {"x": 760, "y": 520}
assert pc.find(button, area=(0, 0, 500, 500)) is None
assert pc.click_on(button) == {"x": 760, "y": 520}
assert pc.wait_until_still(10)
assert not pc.wait_until_gone(button, timeout=0.3)
try:
    pc.wait_for(button, timeout=0.3, area=(0, 0, 500, 500))
    raise AssertionError("found")
except dezkvm.PictureNotFound as e:
    assert "button.png" in str(e)

# Mouse, keyboard and power
pc.move(10, 10)
pc.click(20, 20, "right")
pc.drag(20, 20, 200, 200)
pc.scroll(20, 20, direction="up")
pc.type("hello")
pc.press("Ctrl+C", times=2)
fails("bad_request", pc.press, "Hyper")
pc.power("reset")

# Files. The server ends the first connection of the upload in the middle
source, target = os.path.join(folder, "source.bin"), os.path.join(folder, "target.bin")
content = random.Random(1).randbytes(5000000) if hasattr(random.Random, "randbytes") else os.urandom(5000000)
with open(source, "wb") as f:
    f.write(content)
seen = []
result = pc.upload(source, "/data/file.bin", progress=lambda done, size: seen.append((done, size)))
assert result["done"] and seen[-1] == (5000000, 5000000)
assert pc.read("/data/file.bin") == content
fails("exists", pc.upload, source, "/data/file.bin")
pc.upload(source, "/data/file.bin", replace=True)
assert pc.download("/data/file.bin", target) == target
assert open(target, "rb").read() == content
pc.write("/note.txt", "Gr\u00fc\u00dfe")
fails("exists", pc.write, "/note.txt", "other")
pc.write("/note.txt", b"other", replace=True)
pc.write("/empty", "")
assert pc.download("/empty", target) and os.path.getsize(target) == 0
pc.make_folder("/new")
pc.rename("/note.txt", "/new/note 1&2.txt")
assert [f["name"] for f in pc.files("/new")] == ["note 1&2.txt"]
assert pc.read("/new/note 1&2.txt") == b"other"
pc.delete("/new")
fails("not_found", pc.files, "/new")
pc.connect_drive("computer")
fails("drive_not_here", pc.files)
pc.connect_drive("kvm")

# Images and jobs
kvm.add_image(source, "tiny.img")
assert kvm.images() == [{"name": "tiny.img", "size_bytes": 5000000}]
fails("exists", kvm.add_image, source, "tiny.img")
assert pc.write_image("tiny.img").info["kind"] == "image"
kvm.delete_image("tiny.img")
job = kvm.copy(pc, "/data", "KVM Port 2", hand_over=True)
assert not job.is_over
fails("timeout", job.wait, timeout=0.5)
job.cancel()
assert [j.id for j in kvm.jobs()] == ["j1", "j3"]
assert kvm.jobs()[1].wait().is_over

# Events
events = kvm.events(["power_off"], port=pc)
assert next(events)["type"] == "hello"
threading.Timer(0.3, lambda: urllib.request.urlopen(address + "/test/power-off", context=ssl._create_unverified_context())).start()
event = next(events)
assert event["type"] == "power_off" and event["port"]["name"] == "KVM Port 1", event
events.close()
fails("bad_request", next, kvm.events("sunrise"))

# Webhooks
assert dezkvm.check_signature("secret", b"body", "sha256=dc46983557fea127b43af721467eb9b3fde2338fe3e14f51952aa8478c13d355")
assert not dezkvm.check_signature("secret", b"body", None)
print("everything works")
