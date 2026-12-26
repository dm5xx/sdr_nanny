#!/usr/bin/env python3
"""Compares what a release of AetherSDR says to a FlexRadio with the release this program was checked against.

    python tools/aether_check.py              # the newest release; exit 1 if there is something to look at
    python tools/aether_check.py v26.12.4     # a certain one
    python tools/aether_check.py --accept     # writes its words to tools/aether_words.txt after everything is decided

Words are all short strings in AetherSDR's Flex backend: commands, their keys and the keys it reads. A new one is either
something to support, an entry in `lacking`, `echoed` or `verbs` of flex/aether.go, or none of our business. The controls
on the screen are the other half: tools/aether_shots.py. Steps: .claude/context/workflows.md, "New AetherSDR".
"""
import io
import json
import os
import re
import sys
import tarfile
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
WORDS = os.path.join(ROOT, "tools", "aether_words.txt")
REPO = "aethersdr/AetherSDR"
STRING = re.compile(r'"((?:[^"\\\n]|\\.){1,80})"')


def get(url):
    with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "aether-check"}), timeout=60) as r:
        return r.read()


def newest():
    tags = [r["tag_name"] for r in json.loads(get(f"https://api.github.com/repos/{REPO}/releases?per_page=30")) if re.fullmatch(r"v[\d.]+", r["tag_name"]) and not r["prerelease"]]
    return max(tags, key=lambda t: [int(n) for n in t[1:].split(".")])


def words(tag):
    found = set()
    with tarfile.open(fileobj=io.BytesIO(get(f"https://codeload.github.com/{REPO}/tar.gz/refs/tags/{tag}"))) as tar:
        for m in tar:
            if m.isfile() and "/src/core/backends/flex/" in m.name and m.name.endswith((".cpp", ".h")):
                text = tar.extractfile(m).read().decode("utf-8", "replace")
                for line in text.splitlines():
                    if line.lstrip().startswith(("//", "#include", "*")) or "qCWarning" in line or "qCDebug" in line or "qCInfo" in line:
                        continue
                    for s in STRING.findall(line):
                        if re.fullmatch(r"[a-z][a-z0-9_]*=?|[a-z_]+ [a-z0-9_%=. ]*(\\\")?", s):  # a key, or a command
                            found.add(s.strip())
    return found


def main():
    names = [a for a in sys.argv[1:] if not a.startswith("--")]
    tag = names[0] if names else newest()
    old_tag, old = "", set()
    if os.path.exists(WORDS):
        with open(WORDS, encoding="utf-8") as f:
            old_tag, *lines = f.read().splitlines()
        old = set(lines)
    if tag == old_tag:
        print(f"AetherSDR {tag} is the release this program was checked against")
        return 0
    new = words(tag)
    print(f"AetherSDR {old_tag or '-'} -> {tag}")
    for title, w in (("new", new - old), ("gone", old - new)):
        print(f"{title}: {len(w)}")
        for s in sorted(w) if old else []:
            print("   ", s)
    if "--accept" in sys.argv:
        with open(WORDS, "w", encoding="utf-8", newline="\n") as f:
            f.write("\n".join([tag, *sorted(new)]) + "\n")
        return 0
    return 1


sys.exit(main())
