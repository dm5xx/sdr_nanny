"""Copies the DLLs and plugins sdr-nanny.exe and airspyhf.dll need from MSYS2 next to it, with the licences of their packages.

    python packaging/deploy.py <folder with sdr-nanny.exe> <ucrt64 folder>

windeployqt of MSYS2 copies only Qt itself, not the libraries Qt depends on; this follows the imports.
"""
import glob
import os
import re
import shutil
import subprocess
import sys

out, root = os.path.abspath(sys.argv[1]), os.path.abspath(sys.argv[2])
bindir = os.path.join(root, "bin")
PLUGINS = ["platforms/qwindows.dll"]


def imports(path):
    text = subprocess.run([os.path.join(bindir, "objdump.exe"), "-p", path], capture_output=True, text=True, check=True).stdout
    return re.findall(r"DLL Name: (\S+)", text)


todo = [p for p in (os.path.join(out, n) for n in ("sdr-nanny.exe", "airspyhf.dll")) if os.path.exists(p)]
for p in PLUGINS:
    target = os.path.join(out, p)
    os.makedirs(os.path.dirname(target), exist_ok=True)
    shutil.copy2(os.path.join(root, "share", "qt6", "plugins", p), target)
    todo.append(target)
dlls = set()
while todo:
    for name in imports(todo.pop()):
        source = os.path.join(bindir, name)
        if name.lower() not in dlls and os.path.exists(source):  # the others belong to Windows
            dlls.add(name.lower())
            shutil.copy2(source, out)
            todo.append(source)

pacman = os.path.join(os.path.dirname(root), "usr", "bin", "pacman.exe")
base = os.path.basename(root)
owners = subprocess.run([pacman, "-Qoq", *(f"/{base}/bin/{d}" for d in sorted(dlls))], capture_output=True, text=True, check=True).stdout.split()
for package in sorted(set(owners)):
    short = re.sub(r"^mingw-w64-ucrt-x86_64-", "", package)
    source = os.path.join(root, "share", "licenses", short)
    if os.path.isdir(source):
        shutil.copytree(source, os.path.join(out, "Lizenzen", short), dirs_exist_ok=True)
    elif found := glob.glob(os.path.join(root, "share", short, "*", "LICENSE")):  # icu
        os.makedirs(os.path.join(out, "Lizenzen", short), exist_ok=True)
        shutil.copy2(found[0], os.path.join(out, "Lizenzen", short))
    else:
        print("no licence folder:", short)
print(f"{len(dlls)} DLLs from {len(set(owners))} packages")
