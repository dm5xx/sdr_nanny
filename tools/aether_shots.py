#!/usr/bin/env python3
"""Pictures of AetherSDR's control panels and the places of all their controls, for the page "AetherSDR" of the window.

    python tools/aether_shots.py <folder of the portable AetherSDR> <engine.exe> [--check]

Starts the engine with simulated receivers and AetherSDR with its own empty settings (AETHER_SETTINGS_DIR, transmitting
pinned off), connects them, and writes app/aether.png and app/aether.json. After a new release of AetherSDR: run it, then
`go test ./flex -run Aether` names every control nobody has decided on yet (flex/aether.go). --check only compares the
controls with app/aether.json. Needs Pillow; no other SDR-Nanny may run. Windows only. See workflows.md.
"""
import json
import os
import subprocess
import sys
import tempfile
import time

from PIL import Image, ImageDraw, ImageFont

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
APP = os.path.join(ROOT, "app")
CONTROLS = ("QPushButton", "QToolButton", "QSlider", "QComboBox", "QWidget", "ClickableLabel", "QLabel")
# name, class, caption, place in the picture
PANELS = [
    ("menu", "SpectrumOverlayMenu", "", (10, 30)),
    ("vfo", "VfoWidget", "Slice-Fenster, Karte DSP", (110, 30)),
    ("rx", "RxApplet", "RX Controls", (435, 30)),
    ("tx", "TxApplet", "TX Controls", (755, 30)),
    ("phone", "PhoneApplet", "Phone", (755, 233)),
    ("eq", "EqApplet", "Equalizer", (110, 336)),
    ("pcw", "PhoneCwApplet", "Phone/CW", (435, 336)),
]
STATUS_AT = (755, 470)
SIZE = (1075, 600)


class Bridge:
    """AetherSDR's automation bridge: one JSON line there, one back (docs/automation-bridge.md)."""

    def __init__(self, token):
        self.token = token
        path = os.path.join(tempfile.gettempdir(), "aethersdr-automation.json")
        for _ in range(60):
            try:
                with open(path) as f:
                    name = os.path.basename(json.load(f)["socket"])
                self.pipe = open(rf"\\.\pipe\{name}", "r+b", buffering=0)
                return
            except (OSError, ValueError, KeyError):
                time.sleep(.5)
        sys.exit("AetherSDR does not open its automation bridge")

    def ask(self, line="", **command):
        text = json.dumps({**command, "token": self.token}) if command else json.dumps({"cmd": line, "token": self.token})
        self.pipe.write(text.encode() + b"\n")
        data = b""
        while not data.endswith(b"\n"):
            data += self.pipe.readline()
        return json.loads(data)


def find(node, wanted):
    if isinstance(node, dict):
        if wanted(node):
            yield node
        for v in node.values():
            if isinstance(v, (dict, list)):
                yield from find(v, wanted)
    elif isinstance(node, list):
        for v in node:
            yield from find(v, wanted)


def controls(node):
    """The visible, named controls below a panel."""
    for c in node.get("children", []):
        if not c.get("visible"):
            continue
        kind = c["class"].split("::")[-1]
        name = c.get("accessibleName") or c.get("text")
        if name and kind in CONTROLS and (kind not in ("QLabel", "QWidget") or "gauge" in name.lower()):
            yield name, c["geometry"]
        yield from controls(c)


def look(bridge, folder):
    for _ in range(40):
        radios = bridge.ask(cmd="connect", action="list").get("radios", [])
        if any(r["name"] == "SDR-Nanny" for r in radios):
            break
        time.sleep(.5)
    else:
        sys.exit("AetherSDR does not find the engine")
    serial = next(r["serial"] for r in radios if r["name"] == "SDR-Nanny")
    print("radio", serial, bridge.ask(cmd="connect", action="local", target=serial).get("ok"))
    for _ in range(40):
        tree = bridge.ask("dumpTree")
        if any(n.get("visible") for n in find(tree, lambda n: n.get("class", "").endswith("::VfoWidget"))):
            break
        time.sleep(.5)
    else:
        sys.exit("no slice")
    bridge.ask(cmd="invoke", target="DSP", action="click")
    time.sleep(2)
    tree = bridge.ask("dumpTree")
    sheet = Image.new("RGB", SIZE, (12, 16, 24))
    draw = ImageDraw.Draw(sheet)
    font = ImageFont.truetype("segoeui.ttf", 15)
    places = {}
    for name, cls, caption, (px, py) in PANELS:
        node = next(n for n in find(tree, lambda n: n.get("class", "").endswith("::" + cls)) if n.get("visible"))
        file = os.path.join(folder, name + ".png")
        target = node.get("objectName") or cls
        if not bridge.ask(cmd="grab", target=target, path=file.replace("\\", "/")).get("ok"):
            sys.exit("no picture of " + cls)
        image = Image.open(file).convert("RGB")
        g = node["geometry"]
        scale = image.width / g["w"]
        sheet.paste(image, (px, py))
        draw.text((px, py - 22), caption, font=font, fill=(150, 170, 190))
        for control, r in controls(node):
            key = f"{name}/{control}"
            if key in places:
                continue
            places[key] = [round(px + (r["x"] - g["x"]) * scale), round(py + (r["y"] - g["y"]) * scale), round(r["w"] * scale), round(r["h"] * scale)]
    file = os.path.join(folder, "main.png")
    main = next(n for n in find(tree, lambda n: n.get("class", "").endswith("MainWindow")))
    bridge.ask(cmd="grab", target="MainWindow", path=file.replace("\\", "/"))
    image = Image.open(file).convert("RGB")
    scale = image.width / main["geometry"]["w"]
    rects = {}
    bar = next(find(tree, lambda n: n.get("class") == "QStatusBar"))
    for n in find(bar, lambda n: n.get("class") == "QLabel" and n.get("visible") and n.get("accessibleName")):
        g = n["geometry"]
        rects[n["accessibleName"]] = [round((g["x"] - main["geometry"]["x"]) * scale), round((g["y"] - main["geometry"]["y"]) * scale), round(g["w"] * scale), round(g["h"] * scale)]
    if "Full duplex" not in rects:
        sys.exit("status bar has changed")
    # The words on the left, not the numbers in the middle.
    rects = {t: r for t, r in rects.items() if r[0] <= rects["Full duplex"][0]}
    left, top = min(r[0] for r in rects.values()) - 4, min(r[1] for r in rects.values()) - 2
    right, bottom = max(r[0] + r[2] for r in rects.values()) + 4, max(r[1] + r[3] for r in rects.values()) + 2
    shrink = min(1, (SIZE[0] - STATUS_AT[0] - 10) / (right - left))
    part = image.crop((left, top, right, bottom))
    sheet.paste(part.resize((round(part.width * shrink), round(part.height * shrink)), Image.LANCZOS), STATUS_AT)
    draw.text((STATUS_AT[0], STATUS_AT[1] - 22), "Leiste unten", font=font, fill=(150, 170, 190))
    for t, r in rects.items():
        places["bar/" + t] = [round(STATUS_AT[0] + (r[0] - left) * shrink), round(STATUS_AT[1] + (r[1] - top) * shrink), round(r[2] * shrink), round(r[3] * shrink)]
    return sheet, places


def main():
    check = "--check" in sys.argv
    portable, engine = [a for a in sys.argv[1:] if not a.startswith("--")]
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as folder:
        token = "sdr-nanny"
        conf = os.path.join(folder, "sim.conf")
        open(conf, "w").close()
        env = {**os.environ, "AETHER_AUTOMATION": "1", "AETHER_AUTOMATION_NO_TX": "1", "AETHER_MCP_TOKEN": token, "AETHER_SETTINGS_DIR": folder}
        started = []
        try:
            started.append(subprocess.Popen([engine, "-config", conf, "-sim", "-web", ""], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            stale = os.path.join(tempfile.gettempdir(), "aethersdr-automation.json")
            if os.path.exists(stale):
                os.remove(stale)  # AetherSDR writes it anew
            started.append(subprocess.Popen([os.path.join(portable, "AetherSDR.exe")], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            bridge = Bridge(token)
            version = bridge.ask("ping")["version"]
            sheet, places = look(bridge, folder)
            bridge.pipe.close()
        finally:
            for p in reversed(started):
                p.terminate()
                p.wait(10)
    target = os.path.join(APP, "aether.json")
    old = {}
    if os.path.exists(target):
        with open(target, encoding="utf-8") as f:
            old = json.load(f)["Controls"]
    print(f"AetherSDR {version}: {len(places)} controls")
    print("new: ", sorted(set(places) - set(old)))
    print("gone:", sorted(set(old) - set(places)))
    if check:
        sys.exit(set(places) != set(old))
    sheet.save(os.path.join(APP, "aether.png"), optimize=True)
    with open(target, "w", encoding="utf-8", newline="\n") as f:
        json.dump({"Version": version, "Width": SIZE[0], "Height": SIZE[1], "Controls": dict(sorted(places.items()))}, f, ensure_ascii=False, indent=0)
        f.write("\n")


main()
