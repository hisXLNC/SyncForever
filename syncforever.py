#!/usr/bin/env python3
"""SyncForever - back up and sync WoW settings through a cloud drive folder.

Runs outside the game (addons cannot touch the network or disk). It zips the
WTF folder into a folder that your cloud drive app (OneDrive, Google Drive,
Dropbox, iCloud...) keeps in sync, and restores the newest snapshot on any
other PC. Only the Python standard library is used.
"""
import argparse
import base64
import getpass
import hashlib
import json
import os
import platform
import re
import shutil
import socket
import ssl
import stat
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET
import zipfile
import zlib
from datetime import datetime, timedelta, timezone
from pathlib import Path

APP_DIR = Path(os.environ.get("SYNCFOREVER_HOME") or Path.home() / ".syncforever")
CONFIG_FILE = APP_DIR / "config.json"
STATE_FILE = APP_DIR / "state.json"
LOCAL_BACKUPS = APP_DIR / "local-backups"
CLOUD_SUBDIR = "SyncForever"
MANIFEST = "_syncforever_manifest.json"
ADDON_NAME = "SyncForever"
SKIP_SUFFIXES = (".bak", ".old", ".tmp")
DEFAULT_KEEP = 7
IS_WINDOWS = platform.system() == "Windows"
IS_MAC = platform.system() == "Darwin"
WEBDAV_CACHE = APP_DIR / "webdav-cache"
CHOICE_HANDLER = None            # the window replaces console questions with dialogs
CANCEL = threading.Event()       # set to stop waiting for the game


class SyncError(Exception):
    pass


# ---------------------------------------------------------------- helpers

def load_json(path, default):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return default


def save_json(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(data, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def ask(prompt, default=None):
    suffix = f" [{default}]" if default else ""
    try:
        answer = input(f"{prompt}{suffix}: ").strip().strip('"')
    except EOFError:
        answer = ""
    return answer or (default or "")


def ask_choice(prompt, options):
    """options: list of (key, label). Returns the chosen key."""
    if CHOICE_HANDLER:
        return CHOICE_HANDLER(prompt, options)
    print(prompt)
    for i, (_, label) in enumerate(options, 1):
        print(f"  {i}. {label}")
    while True:
        answer = ask("Choose a number")
        if answer.isdigit() and 1 <= int(answer) <= len(options):
            return options[int(answer) - 1][0]
        if not sys.stdin.isatty():
            raise SyncError("A choice is needed but there is no one to ask. Use --prefer cloud or --prefer local.")


def human_size(n):
    for unit in ("bytes", "KB", "MB", "GB"):
        if n < 1024 or unit == "GB":
            return f"{n:.0f} {unit}" if unit == "bytes" else f"{n:.1f} {unit}"
        n /= 1024


def human_age(epoch):
    seconds = max(0, time.time() - epoch)
    for size, name in ((86400, "day"), (3600, "hour"), (60, "minute")):
        if seconds >= size:
            count = int(seconds // size)
            return f"{count} {name}{'s' if count != 1 else ''} ago"
    return "just now"


def when_text(epoch):
    """Date and time on this PC's clock, e.g. 2026-12-02 17:02."""
    return datetime.fromtimestamp(epoch).strftime("%Y-%m-%d %H:%M")


def long_when(epoch):
    """Date and time for picking a backup, e.g. Wed 2 Dec 2026, 17:02:45."""
    moment = datetime.fromtimestamp(epoch)
    return f"{moment.strftime('%a')} {moment.day} {moment.strftime('%b %Y, %H:%M:%S')}"


def safe_name(text):
    return re.sub(r"[^A-Za-z0-9-]+", "-", text).strip("-") or "PC"


# ---------------------------------------------------------------- detection

def detect_wow_dirs():
    """Return candidate game folders (the ones that hold WTF and Interface)."""
    bases = []
    if IS_WINDOWS:
        for drive in "CDEFGHIJ":
            root = Path(f"{drive}:\\")
            if root.exists():
                for sub in ("Program Files (x86)", "Program Files", "Games", "Blizzard", ""):
                    bases.append(root / sub / "World of Warcraft")
    elif IS_MAC:
        bases.append(Path("/Applications/World of Warcraft"))
    else:
        bases.append(Path.home() / "Games" / "World of Warcraft")
    found = []
    for base in bases:
        if base.is_dir():
            for child in sorted(base.iterdir()):
                if child.is_dir() and re.fullmatch(r"_\w+_", child.name):
                    found.append(child)
    found.sort(key=lambda p: (p.name.lower() != "_forever_", str(p)))
    return found


def detect_cloud_dirs():
    home = Path.home()
    candidates = [os.environ.get(v) for v in ("OneDrive", "OneDriveConsumer", "OneDriveCommercial")]
    candidates += [home / "OneDrive", home / "Dropbox", home / "Google Drive", home / "My Drive",
                   home / "Library" / "Mobile Documents" / "com~apple~CloudDocs", home / "iCloudDrive"]
    if IS_WINDOWS:
        candidates += [Path(f"{d}:\\My Drive") for d in "GHIJ"]
    cloud_storage = home / "Library" / "CloudStorage"
    if cloud_storage.is_dir():
        for child in cloud_storage.iterdir():
            candidates.append(child / "My Drive" if (child / "My Drive").is_dir() else child)
    seen, found = set(), []
    for c in candidates:
        if c and Path(c).is_dir() and str(Path(c)).lower() not in seen:
            seen.add(str(Path(c)).lower())
            found.append(Path(c))
    return found


def game_executables(wow_dir):
    if IS_MAC:
        return sorted(wow_dir.glob("*.app"))
    skip = ("crash", "error", "voice", "repair", "launcher")
    return sorted(p for p in wow_dir.glob("*.exe")
                  if p.name.lower().startswith("wow") and not any(s in p.name.lower() for s in skip))


# Not the game: crash reporters and popular addon tools whose names start with "wow".
HELPER_PROCESSES = ("blizzarderror", "crash", "repair", "wowup", "wowhead", "wowanalyzer", "wowmatrix")


def parse_tasklist(text):
    """Process names from 'tasklist /fo csv /nh' output."""
    names = []
    for line in text.splitlines():
        line = line.strip()
        if line.startswith('"') and '","' in line:
            names.append(line.split('","')[0].strip('"'))
    return names


def list_processes():
    """(pid, command) for every running process. Raises if the list can't be obtained."""
    found = []
    try:
        if IS_WINDOWS:
            flags = getattr(subprocess, "CREATE_NO_WINDOW", 0)
            out = subprocess.run(["tasklist", "/fo", "csv", "/nh"], capture_output=True, text=True,
                                 timeout=30, creationflags=flags).stdout
            found = [(0, name) for name in parse_tasklist(out)]
            if not found:  # tasklist missing or blocked: ask PowerShell instead
                out = subprocess.run(["powershell", "-NoProfile", "-Command",
                                      "Get-Process | ForEach-Object { $_.ProcessName }"],
                                     capture_output=True, text=True, timeout=60, creationflags=flags).stdout
                found = [(0, line.strip()) for line in out.splitlines() if line.strip()]
        else:
            out = subprocess.run(["ps", "-A", "-o", "pid=,command="], capture_output=True, text=True, timeout=30).stdout
            for line in out.splitlines():
                pid, _, command = line.strip().partition(" ")
                if pid.isdigit() and command.strip():
                    found.append((int(pid), command.strip()))
    except (OSError, subprocess.SubprocessError):
        found = []
    if not found:
        raise SyncError("Couldn't check whether WoW is running, so nothing was synced to be safe. "
                        "Close the game and try again.")
    return found


def find_game_process(wow_dir, processes=None):
    """Name of a running WoW process, or None. Errs on the side of 'running'.

    Raises SyncError when the process list can't be read: not knowing is treated as unsafe.
    """
    processes = list_processes() if processes is None else processes
    if IS_WINDOWS:
        ours = {p.stem.lower() for p in Path(wow_dir).glob("*.exe")}
        for _, name in processes:
            stem = name.lower()
            stem = stem[:-4] if stem.endswith(".exe") else stem
            if any(h in stem for h in HELPER_PROCESSES):
                continue
            if stem in ours or re.fullmatch(r"wow[\w-]*", stem):
                return name
        return None
    folder = str(wow_dir).lower()
    for pid, command in processes:
        lower = command.lower()
        if pid == os.getpid() or any(h in lower for h in HELPER_PROCESSES):
            continue
        program = lower.split(" ", 1)[0].rsplit("/", 1)[-1].lstrip("-")
        if program in ("sh", "bash", "zsh", "dash", "fish", "ksh"):
            continue  # a script that merely mentions the game; the game itself is its own process
        if (folder in lower or "world of warcraft.app/contents/macos" in lower
                or re.search(r"(^|[\\/ ])wow[\w-]*\.exe\b", lower)):
            return command.split("/")[-1][:60]
    return None


def game_running(wow_dir):
    """True if WoW is running, or if that can't be determined."""
    try:
        return find_game_process(wow_dir) is not None
    except SyncError:
        return True


# ---------------------------------------------------------------- config

SHARED_DEFAULTS = {"keep": DEFAULT_KEEP, "include_addon_settings": True, "include_game_settings": True,
                   "include_config_wtf": False, "include_addons": False}
# What can be switched on and off, by the name used with the 'set' command.
OPTION_NAMES = {"addon-settings": "include_addon_settings", "game-settings": "include_game_settings",
                "graphics": "include_config_wtf", "addon-files": "include_addons"}
OPTION_ALIASES = {"addons": "addon-files", "addonsettings": "addon-settings", "gamesettings": "game-settings",
                  "wow-settings": "game-settings", "addon-install": "addon-files"}
OPTION_HELP = {
    "addon-settings": "every addon's saved settings (the SavedVariables files)",
    "game-settings": "the game's own settings: keybinds, macros, interface options, chat and layout",
    "graphics": "Config.wtf: resolution, quality, sound and display settings",
    "addon-files": "the addons themselves, so a new PC needs no addon installs (much larger backups)",
}


def shared_file(cfg):
    return Path(cfg["cloud_dir"]) / CLOUD_SUBDIR / "options.json"


def apply_shared(cfg):
    """Options live in the cloud folder so every PC uses the same ones."""
    shared = load_json(shared_file(cfg), {})
    for key, default in SHARED_DEFAULTS.items():
        value = shared.get(key, cfg.get(key, default))
        cfg[key] = max(1, int(value)) if key == "keep" else bool(value)
    return cfg


def save_shared(cfg):
    save_json(shared_file(cfg), {key: cfg[key] for key in SHARED_DEFAULTS})


def opts_of(cfg):
    return {key: cfg[key] for key in OPTION_NAMES.values()}


def save_state(cfg, digest, snapshot_name):
    save_json(STATE_FILE, {"last_hash": digest, "last_snapshot": snapshot_name, "opts": opts_of(cfg)})


def wtf_dir(cfg):
    """The settings folder: inside the game folder unless this PC was told otherwise."""
    return Path(cfg.get("wtf_dir") or Path(cfg["wow_dir"]) / "WTF")


def addons_dir(cfg):
    return Path(cfg.get("addons_dir") or Path(cfg["wow_dir"]) / "Interface" / "AddOns")


def roots(cfg):
    result = {"WTF": wtf_dir(cfg)}
    if cfg["include_addons"]:
        result["AddOns"] = addons_dir(cfg)
    return result


def looks_like_game_folder(folder):
    folder = Path(folder)
    return (any((folder / name).is_dir() for name in ("WTF", "Interface", "Data"))
            or any(folder.glob("*.exe")) or any(folder.glob("*.app")))


def check_folders(cfg):
    """Make sure the places SyncForever reads from and restores into are really there.

    Without this, a moved game or an unplugged drive would make a restore build a
    fresh settings folder in the wrong place.
    """
    wow = Path(cfg["wow_dir"])
    hint = "Nothing was changed. Was the game moved or a drive unplugged? Choose the folder again in Settings."
    if not wow.is_dir():
        raise SyncError(f"The game folder is missing: {wow}\n{hint}")
    if not looks_like_game_folder(wow):
        raise SyncError(f"This doesn't look like a WoW game folder any more: {wow}\n{hint}")
    for key, what in (("wtf_dir", "settings (WTF)"), ("addons_dir", "addons")):
        if cfg.get(key) and not Path(cfg[key]).is_dir():
            raise SyncError(f"The {what} folder chosen in Settings is missing: {cfg[key]}\n{hint}")


def file_crc(path):
    value = 0
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            value = zlib.crc32(chunk, value)
    return value


def category(arc):
    """Which switch a file belongs to."""
    lower = arc.lower()
    if lower.startswith("addons/"):
        return "include_addons"
    if lower == "wtf/config.wtf":
        return "include_config_wtf"  # graphics/display settings are specific to each PC
    name = lower.rsplit("/", 1)[-1]
    if "/savedvariables/" in lower and not name.startswith("blizzard_"):
        return "include_addon_settings"
    if name == "addons.txt":
        return "include_addon_settings"  # which addons are enabled per character
    return "include_game_settings"


def snapshot_dir(cfg):
    return Path(cfg["cloud_dir"]) / CLOUD_SUBDIR / "snapshots"


# ---------------------------------------------------------------- file sets

def skipped(arc, cfg):
    lower = arc.lower()
    if lower.endswith(SKIP_SUFFIXES):
        return True
    if not cfg[category(arc)]:
        return True
    return lower.endswith(f"/savedvariables/{ADDON_NAME.lower()}.lua")  # our own status file


def collect(cfg):
    """Map archive name -> local path for every file that takes part in the sync."""
    files = {}
    for root_name, root in roots(cfg).items():
        if not root.is_dir():
            continue
        for dirpath, _, filenames in os.walk(root):
            for name in filenames:
                path = Path(dirpath) / name
                arc = root_name + "/" + path.relative_to(root).as_posix()
                if not skipped(arc, cfg):
                    files[arc] = path
    return files


def file_hash(path):
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def state_hash(files):
    digest = hashlib.sha256()
    for arc in sorted(files):
        digest.update(f"{arc}\0{file_hash(files[arc])}\n".encode("utf-8"))
    return digest.hexdigest()


# ---------------------------------------------------------------- snapshots

def list_snapshots(cfg):
    folder = snapshot_dir(cfg)
    return sorted(folder.glob("*.zip")) if folder.is_dir() else []


def read_manifest(path):
    try:
        with zipfile.ZipFile(path) as zf:
            return json.loads(zf.read(MANIFEST).decode("utf-8"))
    except (OSError, KeyError, ValueError, zipfile.BadZipFile):
        raise SyncError(f"The backup {path.name} can't be read yet. Your cloud drive app may still be "
                        "downloading it - wait for it to finish syncing and try again.")


def write_snapshot(cfg, files, digest, folder):
    folder.mkdir(parents=True, exist_ok=True)
    # Names sort by time. Always sort after the newest existing backup, even if
    # two PCs back up in the same second or their clocks disagree slightly.
    when = datetime.now(timezone.utc).replace(microsecond=0)
    existing = sorted(folder.glob("*.zip"))
    if existing:
        try:
            newest = datetime.strptime(existing[-1].name[:15], "%Y%m%d-%H%M%S").replace(tzinfo=timezone.utc)
            if newest >= when:
                when = newest + timedelta(seconds=1)
        except ValueError:
            pass
    stamp = when.strftime("%Y%m%d-%H%M%S")
    target = folder / f"{stamp}_{safe_name(cfg['pc_name'])}.zip"
    partial = target.with_suffix(".partial")
    total = 0
    with zipfile.ZipFile(partial, "w", zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
        for arc in sorted(files):
            zf.write(files[arc], arc)
            total += files[arc].stat().st_size
        zf.writestr(MANIFEST, json.dumps({
            "pc": cfg["pc_name"], "time": int(time.time()), "hash": digest,
            "game": Path(cfg["wow_dir"]).name,
            "made_utc": datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M:%S UTC"),
            "made_local": datetime.now().astimezone().strftime("%Y-%m-%d %H:%M:%S %z"),
            "files": len(files), "bytes": total, "roots": sorted(roots(cfg)), "opts": opts_of(cfg),
        }))
    os.replace(partial, target)
    return target


def prune(folder, keep):
    snaps = sorted(folder.glob("*.zip"))
    for old in snaps[:-keep] if keep > 0 else []:
        try:
            old.unlink()
        except OSError:
            pass


def do_backup(cfg, files=None, digest=None):
    require_game_closed(cfg, settle=False)
    files = collect(cfg) if files is None else files
    if not files:
        raise SyncError(f"No settings found in {roots(cfg)['WTF']}. Start the game once on this PC first.")
    digest = digest or state_hash(files)
    target = write_snapshot(cfg, files, digest, snapshot_dir(cfg))
    # Make sure the copy is a consistent picture: nothing changed and the game didn't start meanwhile.
    problem = None
    try:
        if find_game_process(Path(cfg["wow_dir"])):
            problem = "WoW started during the backup"
        elif state_hash(collect(cfg)) != digest:
            problem = "Your settings changed during the backup"
    except (SyncError, OSError) as err:
        problem = str(err)
    if problem:
        target.unlink(missing_ok=True)
        raise SyncError(f"{problem}, so that backup was thrown away. Nothing else was changed; try again "
                        "with the game closed.")
    prune(snapshot_dir(cfg), cfg["keep"])
    save_state(cfg, digest, target.name)
    write_status(cfg, "backup", cfg["pc_name"])
    where = "" if uses_webdav(cfg) else f" -> {target}"
    print(f"Backed up {len(files)} files ({human_size(target.stat().st_size)}) at {when_text(time.time())}{where}")
    return target


def is_read_only(path):
    try:
        return not os.stat(path).st_mode & stat.S_IWUSR
    except OSError:
        return False


def check_archive(zf, snapshot_name, all_roots):
    """Every file name in a backup, after refusing anything that could land outside the game's settings."""
    if zf.testzip() is not None:
        raise SyncError(f"The backup {snapshot_name} is damaged or still downloading. Try again shortly.")
    names = [n for n in zf.namelist() if n != MANIFEST and not n.endswith("/")]
    if len(set(n.lower() for n in names)) != len(names):
        raise SyncError(f"The backup {snapshot_name} lists the same file twice; not restoring it.")
    for name in names:
        parts = name.split("/")
        if (parts[0] not in all_roots or len(parts) < 2 or ".." in parts or "." in parts or "" in parts
                or "\\" in name or ":" in name or name.startswith("/") or "\0" in name):
            raise SyncError(f"The backup {snapshot_name} contains an unexpected path ({name!r}); not restoring it.")
    return names


def do_restore(cfg, snapshot):
    require_game_closed(cfg, settle=False)
    manifest = read_manifest(snapshot)
    all_roots = roots(dict(cfg, include_addons=True))
    snap_roots = [r for r in manifest.get("roots", ["WTF"]) if r in roots(cfg)]
    left_alone = []
    with zipfile.ZipFile(snapshot) as zf:
        names = check_archive(zf, snapshot.name, all_roots)
        names = [n for n in names if n.split("/")[0] in snap_roots and not skipped(n, cfg)]
        if not names:
            raise SyncError(f"The backup {snapshot.name} has no settings in it; not restoring it.")
        theirs, mine = str(manifest.get("game") or ""), Path(cfg["wow_dir"]).name
        flavor = r"_\w+_"
        if re.fullmatch(flavor, theirs) and re.fullmatch(flavor, mine) and theirs.lower() != mine.lower():
            answer = ask_choice(f"This backup was made from a different version of the game ({theirs}) than "
                                f"the game folder on this PC ({mine}). Restoring it here may be a mistake.",
                                [("cancel", "Don't restore (check the game folder in Settings)"),
                                 ("go", f"Restore into {mine} anyway")])
            if answer != "go":
                raise SyncError("Nothing was restored.")

        current = collect(cfg)
        if current:  # keep a local copy of what is about to be replaced
            saved = write_snapshot(cfg, current, state_hash(current), LOCAL_BACKUPS)
            with zipfile.ZipFile(saved) as check:
                if check.testzip() is not None or len(check.namelist()) != len(current) + 1:
                    raise SyncError("Couldn't save this PC's current settings first, so nothing was restored.")
            for old in sorted(p for p in LOCAL_BACKUPS.glob("*.zip") if p != snapshot)[:-5]:
                try:
                    old.unlink()
                except OSError:
                    pass
            print(f"Saved this PC's current settings first -> {saved}")

        # Last look before touching the game's files.
        require_game_closed(cfg, settle=False)

        wanted, damaged = set(names), []
        made_with = dict({"include_addon_settings": True, "include_game_settings": True,
                          "include_config_wtf": False, "include_addons": "AddOns" in manifest.get("roots", [])},
                         **manifest.get("opts", {}))
        for name in names:
            root_name, rel = name.split("/", 1)
            dest = all_roots[root_name] / rel
            if all_roots[root_name].resolve() not in dest.resolve().parents:
                raise SyncError(f"The backup {snapshot.name} contains an unexpected path ({name!r}); stopped.")
            tmp = dest.with_name(dest.name + ".syncforever-tmp")
            try:
                dest.parent.mkdir(parents=True, exist_ok=True)
                with zf.open(name) as src, open(tmp, "wb") as out:
                    shutil.copyfileobj(src, out)
                if is_read_only(dest):
                    raise PermissionError(name)  # the player made it read-only on purpose
                os.replace(tmp, dest)
            except OSError:
                left_alone.append(name)
                try:
                    tmp.unlink()
                except OSError:
                    pass
                continue
            # Read the file back from where it landed and compare it with the backup.
            info = zf.getinfo(name)
            try:
                if dest.stat().st_size != info.file_size or file_crc(dest) != info.CRC:
                    damaged.append(name)
            except OSError:
                damaged.append(name)
            try:
                mtime = time.mktime(info.date_time + (0, 0, -1))
                os.utime(dest, (mtime, mtime))
            except (OSError, ValueError, OverflowError):
                pass
        if damaged:
            raise SyncError(f"{len(damaged)} file(s) did not arrive intact in {all_roots['WTF'].parent} "
                            f"(first: {damaged[0]}). Your previous settings were saved before the restore; "
                            "use Undo in 'Restore a backup...' (or the undo command) to put them back, "
                            "then check the disk.")
        # Remove what the backup doesn't have only after everything new is safely in place.
        for arc, path in current.items():
            if not made_with.get(category(arc)):
                continue  # the backup was made without this kind of file; leave this PC's alone
            if arc.split("/")[0] in snap_roots and arc not in wanted:
                try:
                    if is_read_only(path):
                        raise PermissionError(arc)
                    path.unlink()
                except OSError:
                    left_alone.append(arc)
    save_state(cfg, state_hash(collect(cfg)), snapshot.name)
    write_status(cfg, "restore", manifest.get("pc", "?"))
    print(f"Restored {len(names) - len([n for n in left_alone if n in wanted])} files from "
          f"{manifest.get('pc', '?')}'s backup of {when_text(manifest.get('time', 0))} "
          f"({human_age(manifest.get('time', 0))}), each checked after copying.")
    for root_name in snap_roots:
        if any(n.startswith(root_name + "/") for n in names):
            print(f"  {'Settings' if root_name == 'WTF' else 'Addons'} restored into: {all_roots[root_name]}")
    if left_alone:
        print(f"Left {len(left_alone)} file(s) alone because they are read-only or in use: "
              + ", ".join(sorted(left_alone)[:5]) + ("..." if len(left_alone) > 5 else ""))


def write_status(cfg, action, source_pc):
    """Leave a note the in-game addon reads at login (its SavedVariables file)."""
    account_root = wtf_dir(cfg) / "Account"
    if not account_root.is_dir():
        return
    body = ("SyncForeverDB = {\n"
            f'\t["lastSync"] = {int(time.time())},\n'
            f'\t["lastAction"] = "{action}",\n'
            f'\t["lastPC"] = "{safe_name(source_pc)}",\n'
            f'\t["thisPC"] = "{safe_name(cfg["pc_name"])}",\n'
            f'\t["snapshots"] = {snapshot_count(cfg)},\n'
            "}\n")
    for account in account_root.iterdir():
        if account.is_dir() and account.name != "SavedVariables":
            sv = account / "SavedVariables"
            try:
                sv.mkdir(exist_ok=True)
                (sv / f"{ADDON_NAME}.lua").write_text(body, encoding="utf-8")
            except OSError:
                pass


# ---------------------------------------------------------------- private cloud (WebDAV)

def fetch_certificate(url):
    """Download the NAS's certificate so it can be trusted explicitly (self-signed NAS certs)."""
    parts = urllib.parse.urlsplit(url)
    if parts.scheme != "https" or not parts.hostname:
        raise SyncError("A certificate only applies to an https:// address.")
    try:
        pem = ssl.get_server_certificate((parts.hostname, parts.port or 443), timeout=15)
    except (OSError, ssl.SSLError) as err:
        raise SyncError(f"Couldn't reach {parts.hostname} to read its certificate ({err}).")
    fingerprint = hashlib.sha256(ssl.PEM_cert_to_DER_cert(pem)).hexdigest().upper()
    return pem, ":".join(fingerprint[i:i + 2] for i in range(0, len(fingerprint), 2))


class WebDAV:
    """Just enough WebDAV for a Synology (or Nextcloud, ownCloud, any WebDAV server)."""

    def __init__(self, conf):
        self.root = conf["url"].strip().rstrip("/")
        if not re.match(r"https?://", self.root):
            raise SyncError("The NAS address must start with https:// (or http://).")
        self.base = f"{self.root}/{CLOUD_SUBDIR}"
        self.host = urllib.parse.urlsplit(self.root).hostname or self.root
        token = base64.b64encode(f"{conf.get('user', '')}:{conf.get('password', '')}".encode("utf-8")).decode()
        self.headers = {"Authorization": "Basic " + token, "User-Agent": "SyncForever"}
        context = ssl.create_default_context()
        if conf.get("pinned_cert"):  # trust exactly the certificate the user accepted, nothing else
            context = ssl.create_default_context(cadata=conf["pinned_cert"])
            context.check_hostname = False
            context.verify_flags |= getattr(ssl, "VERIFY_X509_PARTIAL_CHAIN", 0)
        self.opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=context))

    def request(self, method, url, data=None, headers=None, sink=None):
        req = urllib.request.Request(url, data=data, method=method, headers=dict(self.headers, **(headers or {})))
        try:
            with self.opener.open(req, timeout=60) as resp:
                if sink:
                    shutil.copyfileobj(resp, sink)
                    return resp.status, b""
                return resp.status, resp.read()
        except urllib.error.HTTPError as err:
            if err.code == 401:
                raise SyncError(f"{self.host} rejected the user name or password.")
            if err.code == 403:
                raise SyncError(f"{self.host} says this user isn't allowed to use that folder.")
            return err.code, b""
        except (urllib.error.URLError, OSError) as err:
            reason = getattr(err, "reason", err)
            if isinstance(reason, ssl.SSLCertVerificationError):
                raise SyncError(f"{self.host} uses a certificate this PC doesn't trust (common on a NAS). "
                                "Use 'Trust this NAS's certificate' in Settings, or setup --webdav-trust.")
            raise SyncError(f"Can't reach {self.host} ({reason}). Is this PC on the same network or VPN as the NAS?")

    def ensure_dirs(self):
        for url in (self.base, self.base + "/snapshots"):
            status, _ = self.request("MKCOL", url)
            if status in (404, 409):
                raise SyncError(f"The folder in the NAS address doesn't exist: {self.root}")
            if status >= 500:
                raise SyncError(f"{self.host} answered with an error ({status}).")

    def list(self):
        status, body = self.request("PROPFIND", self.base + "/snapshots/", headers={"Depth": "1"})
        if status != 207:
            raise SyncError(f"Couldn't list the backups on {self.host} (answer {status}). Check the address.")
        names = set()
        for href in ET.fromstring(body).iter("{DAV:}href"):
            name = urllib.parse.unquote((href.text or "").rstrip("/").rsplit("/", 1)[-1])
            if re.fullmatch(r"[\w.-]+\.zip", name):
                names.add(name)
        return names

    def download(self, remote, dest):
        dest.parent.mkdir(parents=True, exist_ok=True)
        partial = dest.with_name(dest.name + ".partial")
        with open(partial, "wb") as out:
            status, _ = self.request("GET", f"{self.base}/{remote}", sink=out)
        if status != 200:
            partial.unlink()
            return False
        os.replace(partial, dest)
        return True

    def upload(self, local, remote):
        size = str(local.stat().st_size)
        target = f"{self.base}/{remote}"
        with open(local, "rb") as fh:  # upload under a temporary name so other PCs never see half a file
            status, _ = self.request("PUT", target + ".partial", data=fh, headers={"Content-Length": size})
        if status in (200, 201, 204):
            status, _ = self.request("MOVE", target + ".partial", headers={"Destination": target, "Overwrite": "T"})
            if status in (200, 201, 204):
                return
            self.request("DELETE", target + ".partial")
        with open(local, "rb") as fh:
            status, _ = self.request("PUT", target, data=fh, headers={"Content-Length": size})
        if status not in (200, 201, 204):
            raise SyncError(f"Uploading {remote} to {self.host} failed (answer {status}).")

    def delete(self, remote):
        self.request("DELETE", f"{self.base}/{remote}")


def uses_webdav(cfg):
    return cfg.get("storage") == "webdav"


def remote_pull(cfg, need_all=False):
    """Mirror the NAS into a local working folder (newest backup only unless need_all)."""
    dav = WebDAV(cfg["webdav"])
    dav.ensure_dirs()
    names = dav.list()
    folder = snapshot_dir(cfg)
    folder.mkdir(parents=True, exist_ok=True)
    for cached in folder.glob("*.zip"):
        if cached.name not in names:
            cached.unlink()
    for name in (sorted(names) if need_all else sorted(names)[-1:]):
        if not (folder / name).exists():
            print(f"Downloading {name} from {dav.host}...")
            dav.download(f"snapshots/{name}", folder / name)
    options = shared_file(cfg)
    if not dav.download("options.json", options) and options.exists():
        options.unlink()
    cfg["_remote"] = {"dav": dav, "names": names,
                      "options": options.read_bytes() if options.exists() else None}


def remote_push(cfg):
    remote = cfg.get("_remote")
    if not remote:
        return
    dav, names = remote["dav"], remote["names"]
    folder = snapshot_dir(cfg)
    for snap in sorted(folder.glob("*.zip")):
        if snap.name not in names:
            print(f"Uploading {snap.name} to {dav.host}...")
            dav.upload(snap, f"snapshots/{snap.name}")
            names.add(snap.name)
    for old in sorted(names)[:-cfg["keep"]]:
        dav.delete(f"snapshots/{old}")
        names.discard(old)
        (folder / old).unlink(missing_ok=True)
    options = shared_file(cfg)
    data = options.read_bytes() if options.exists() else None
    if data and data != remote["options"]:
        dav.upload(options, "options.json")
        remote["options"] = data


def open_session(need_all=False):
    cfg = load_json(CONFIG_FILE, None)
    if not cfg:
        raise SyncError("Not set up on this PC yet. Run:  syncforever setup")
    if uses_webdav(cfg):
        remote_pull(cfg, need_all)
    return apply_shared(cfg)


def close_session(cfg):
    if uses_webdav(cfg):
        remote_push(cfg)


def snapshot_count(cfg):
    return len(cfg["_remote"]["names"]) if cfg.get("_remote") else len(list_snapshots(cfg))


def storage_label(cfg):
    if uses_webdav(cfg):
        return f"{cfg['webdav']['url'].rstrip('/')}/{CLOUD_SUBDIR}"
    return str(Path(cfg["cloud_dir"]) / CLOUD_SUBDIR)


# ---------------------------------------------------------------- commands

SETTLE_SECONDS = 4


def require_game_closed(cfg, settle=True):
    """Refuse to go on while WoW is running. There is deliberately no way to override this."""
    check_folders(cfg)
    name = find_game_process(Path(cfg["wow_dir"]))
    if name:
        raise SyncError(f"WoW is running ({name}). Nothing was synced. Close the game first - it rewrites "
                        "its settings when it exits, so syncing now could lose or mix up your settings.")
    if not settle or SETTLE_SECONDS <= 0:
        return
    # The game writes its settings as it exits; give a just-closed game time to finish.
    waited = 0
    while waited < 30:
        newest = 0
        for root in roots(cfg).values():
            if root.is_dir():
                for dirpath, _, filenames in os.walk(root):
                    for filename in filenames:
                        try:
                            newest = max(newest, os.path.getmtime(os.path.join(dirpath, filename)))
                        except OSError:
                            pass
        age = time.time() - newest
        if not 0 <= age < SETTLE_SECONDS:
            break
        if not waited:
            print("Settings were saved a moment ago; waiting for them to settle...")
        time.sleep(1)
        waited += 1
    if waited and find_game_process(Path(cfg["wow_dir"])):
        raise SyncError("WoW started while waiting. Nothing was synced.")


def cmd_sync(cfg, args):
    require_game_closed(cfg)
    state = load_json(STATE_FILE, {})
    files = collect(cfg)
    digest = state_hash(files) if files else None
    snaps = list_snapshots(cfg)
    latest = snaps[-1] if snaps else None

    needs_backup = digest is not None and digest != state.get("last_hash")
    local_changed = needs_backup
    old_opts = state.get("opts")
    if needs_backup and old_opts and old_opts != opts_of(cfg):
        # An option was switched; only count real edits, judged by the old file set.
        old_files = collect(dict(cfg, **old_opts))
        local_changed = bool(old_files) and state_hash(old_files) != state.get("last_hash")
    cloud_changed = latest is not None and latest.name != state.get("last_snapshot")

    if cloud_changed:
        manifest = read_manifest(latest)
        if manifest.get("hash") == digest:
            save_state(cfg, digest, latest.name)
            print("Already up to date.")
            return
        if local_changed:
            what = (f"Both this PC and the cloud have changes. The newest cloud backup is from "
                    f"{manifest.get('pc', '?')}, made {when_text(manifest.get('time', 0))} "
                    f"({human_age(manifest.get('time', 0))}).")
            choice = args.prefer or ask_choice(what, [
                ("cloud", "Use the cloud backup (this PC's settings are saved locally first)"),
                ("local", "Keep this PC's settings and upload them as the newest backup"),
                ("skip", "Do nothing for now"),
            ])
            if choice == "cloud":
                do_restore(cfg, latest)
            elif choice == "local":
                do_backup(cfg, files, digest)
            else:
                print("Nothing changed.")
        else:
            do_restore(cfg, latest)
    elif needs_backup:
        do_backup(cfg, files, digest)
    elif digest is None and latest is None:
        raise SyncError("Nothing to sync yet: no settings on this PC and no backups in the cloud folder. "
                        "Start the game once, close it, then run sync again.")
    else:
        print("Already up to date.")


def cmd_backup(cfg, args):
    require_game_closed(cfg)
    do_backup(cfg)


def local_backups():
    return sorted(LOCAL_BACKUPS.glob("*.zip")) if LOCAL_BACKUPS.is_dir() else []


def restore_and_share(cfg, chosen, latest):
    do_restore(cfg, chosen)
    if chosen != latest:
        # These settings are now the ones you want everywhere, so make them the newest backup.
        print("Saving these settings as the newest backup so your other PCs get them too.")
        do_backup(cfg)


def cmd_restore(cfg, args):
    require_game_closed(cfg)
    snaps = list_snapshots(cfg)
    undo = local_backups() if args.pick else []
    if not snaps and not undo:
        raise SyncError(f"No backups found in {storage_label(cfg)}. If you just set up a new PC, wait for "
                        "your cloud drive app to finish syncing.")
    latest = snaps[-1] if snaps else None
    chosen = latest
    if args.pick:
        options = []
        for snap in snaps[-15:][::-1]:
            m = read_manifest(snap)
            made = m.get("time", 0)
            options.append((snap, f"{long_when(made)}  -  {human_age(made)}, from {m.get('pc', '?')}, "
                                  f"{human_size(snap.stat().st_size)}"))
        for snap in undo[::-1]:
            made = read_manifest(snap).get("time", 0)
            options.append((snap, f"Undo: this PC's settings from before a restore on "
                                  f"{long_when(made)} ({human_age(made)})"))
        chosen = ask_choice(f"Which backup do you want to restore into {wtf_dir(cfg)}?", options)
    restore_and_share(cfg, chosen, latest)


def cmd_undo(cfg, args):
    require_game_closed(cfg)
    undo = local_backups()
    if not undo:
        raise SyncError("There is nothing to undo: no restore has replaced settings on this PC yet.")
    restore_and_share(cfg, undo[-1], None)


def cmd_list(cfg, args):
    snaps = list_snapshots(cfg)
    if not snaps:
        print(f"No backups yet in {storage_label(cfg)}")
        return
    total = 0
    for snap in snaps[::-1]:
        m = read_manifest(snap)
        size = snap.stat().st_size
        total += size
        when = datetime.fromtimestamp(m.get("time", 0)).strftime("%Y-%m-%d %H:%M")
        print(f"{when}  {m.get('pc', '?'):<20} {m.get('files', 0):>5} files  {human_size(size):>10}")
    print(f"{len(snaps)} backups, {human_size(total)} in total (keeping the newest {cfg['keep']}).")


def get_status(cfg):
    state = load_json(STATE_FILE, {})
    files = collect(cfg)
    snaps = list_snapshots(cfg)
    manifest = read_manifest(snaps[-1]) if snaps else None
    return {
        "files": len(files),
        "bytes": sum(p.stat().st_size for p in files.values()),
        "backups": snapshot_count(cfg),
        "latest_pc": manifest.get("pc", "?") if manifest else None,
        "latest_time": manifest.get("time", 0) if manifest else None,
        "local_changed": bool(files) and state_hash(files) != state.get("last_hash"),
        "cloud_changed": bool(snaps) and snaps[-1].name != state.get("last_snapshot"),
        "game_running": game_running(Path(cfg["wow_dir"])),
    }


def cmd_status(cfg, args):
    st = get_status(cfg)
    print(f"Game folder : {cfg['wow_dir']}")
    print(f"Settings in : {wtf_dir(cfg)}")
    print(f"Addons in   : {addons_dir(cfg)}")
    print(f"Backups in  : {storage_label(cfg)}")
    print(f"This PC     : {cfg['pc_name']}")
    print_options(cfg)
    print(f"Settings    : {st['files']} files, {human_size(st['bytes'])}")
    if st["latest_pc"]:
        print(f"Newest backup: {when_text(st['latest_time'])} ({human_age(st['latest_time'])}), "
              f"from {st['latest_pc']} ({st['backups']} kept)")
    else:
        print("Newest backup: none yet")
    print("Unsynced changes on this PC: " + ("yes" if st["local_changed"] else "no"))
    print("Newer backup waiting: " + ("yes" if st["cloud_changed"] else "no"))
    print("Game running: " + ("yes" if st["game_running"] else "no"))


def cmd_play(cfg, args):
    """Sync, start the game, wait for it to close, sync again. With wait_only, just the last two."""
    wow_dir = Path(cfg["wow_dir"])
    CANCEL.clear()
    if getattr(args, "wait_only", False):
        if not game_running(wow_dir):
            print("WoW isn't running, so syncing now.")
            return cmd_sync(cfg, args)
        close_session(cfg)
        print("WoW is running. Your settings will be backed up when you quit. Leave this open.")
    else:
        cmd_sync(cfg, args)
        close_session(cfg)
        exes = game_executables(wow_dir)
        launched = False
        if exes and not args.no_launch:
            try:
                subprocess.Popen(["open", str(exes[0])] if IS_MAC else [str(exes[0])], cwd=str(wow_dir))
                launched = True
                print(f"Starting {exes[0].name}...")
            except OSError as err:
                print(f"Couldn't start the game automatically ({err}).")
        if not launched:
            print("Start WoW Forever now (from Battle.net as usual).")
        print("Waiting for the game to start. Leave this open; your settings are backed up when you quit.")
        deadline = time.time() + 15 * 60
        while True:
            try:
                if find_game_process(wow_dir):
                    break
            except SyncError:
                pass
            if time.time() > deadline:
                raise SyncError("The game didn't start within 15 minutes; nothing more to do.")
            if CANCEL.wait(3):
                raise SyncError("Stopped waiting for the game.")
        print("Game is running. Have fun!")
    while game_running(wow_dir):  # "can't tell" counts as running, so this never syncs on a guess
        if CANCEL.wait(5):
            raise SyncError("Stopped waiting. Your settings will be backed up at the next sync.")
    print("Game closed. Backing up...")
    if uses_webdav(cfg):
        remote_pull(cfg)
        apply_shared(cfg)
    cmd_sync(cfg, args)


def cmd_watch(cfg, args):
    args.wait_only = True
    cmd_play(cfg, args)


def cmd_selftest(args):
    """Run the built-in tests in a temporary folder. Never touches the real game or backups."""
    tests = Path(__file__).resolve().parent / "tests" / "test_syncforever.py"
    if not tests.exists():
        raise SyncError("The tests folder is missing from this copy.")
    print("Running the self-test in a temporary folder (your game and backups are not touched)...\n")
    result = subprocess.run([sys.executable, str(tests)])
    if result.returncode:
        raise SyncError("The self-test FAILED on this PC. Don't sync with it until this is sorted out.")
    print("\nSelf-test passed on this PC.")


def print_options(cfg):
    switches = ", ".join(f"{name} {'on' if cfg[key] else 'off'}" for name, key in OPTION_NAMES.items())
    print(f"Syncing     : {switches}, keep {cfg['keep']}")


def cmd_options(cfg, args):
    print_options(cfg)
    for name, text in OPTION_HELP.items():
        print(f"  {name:<15} {text}")
    print(f"  {'keep':<15} how many backups to keep")
    print("Change with:  set addon-settings off   |   set graphics on   |   set keep 14")
    print(f"These apply to every PC (stored with the backups in {storage_label(cfg)}).")


def cmd_set(cfg, args):
    name, value = args.option.lower(), args.value.lower()
    name = OPTION_ALIASES.get(name, name)
    if name == "keep":
        if not value.isdigit():
            raise SyncError("Use a number, e.g.  set keep 14")
        args.count = int(value)
        return cmd_keep(cfg, args)
    if name not in OPTION_NAMES or value not in ("on", "off"):
        raise SyncError("Use:  set <" + " | ".join(OPTION_NAMES) + "> on|off   or   set keep <number>")
    if value == "off" and not any(cfg[key] for other, key in OPTION_NAMES.items() if other != name):
        raise SyncError("That is the only thing still switched on. Leave at least one kind of file to sync.")
    cfg[OPTION_NAMES[name]] = value == "on"
    save_shared(cfg)
    print_options(cfg)
    print("This applies to every PC from its next sync.")
    if name == "graphics" and value == "on":
        print("Note: all PCs will now share one set of graphics settings, including resolution.")
    if name == "addon-files" and value == "on":
        print("Note: backups get much larger (often hundreds of MB each).")
    if value == "off":
        print("Note: files of that kind stay as they are on each PC; they are just no longer synced.")


def cmd_keep(cfg, args):
    if args.count < 1:
        raise SyncError("Keep at least 1 backup.")
    cfg["keep"] = args.count
    save_shared(cfg)
    if not uses_webdav(cfg):  # on a NAS, the upload step removes the extra ones
        prune(snapshot_dir(cfg), cfg["keep"])
    print(f"Keeping the newest {cfg['keep']} backups.")


def install_addon(target_dir):
    source = Path(__file__).resolve().parent / "addon" / ADDON_NAME
    if not source.is_dir():
        print("(In-game addon files not found next to this script; skipping addon install.)")
        return
    dest = Path(target_dir) / ADDON_NAME
    dest.parent.mkdir(parents=True, exist_ok=True)
    shutil.copytree(source, dest, dirs_exist_ok=True)
    print(f"Installed the in-game addon -> {dest}")


def custom_folder(value, default, must_be_named, what):
    """A folder the player picked in place of the standard one. Returns None for the standard one.

    Restoring replaces what is in these folders, so a folder that isn't clearly the game's own is refused.
    """
    text = str(value or "").strip()
    if not text:
        return None
    chosen = Path(text).expanduser().absolute()
    if os.path.normcase(str(chosen)) == os.path.normcase(str(default)):
        return None
    if chosen.name.lower() != must_be_named.lower():
        raise SyncError(f"The {what} folder must be the one named {must_be_named}. You chose: {chosen}")
    if not chosen.is_dir():
        raise SyncError(f"The {what} folder doesn't exist: {chosen}")
    return str(chosen)


def save_setup(wow, storage, cloud, webdav, pc_name, options=None, addon=True, wtf=None, addons=None):
    """Validate and store this PC's setup. Used by both the console and the window."""
    wow_dir = Path(str(wow)).expanduser().absolute()
    if not str(wow).strip() or not wow_dir.is_dir():
        raise SyncError(f"The game folder doesn't exist: {wow}")
    if not looks_like_game_folder(wow_dir):
        raise SyncError(f"That doesn't look like a WoW game folder: {wow_dir}\nChoose the folder that holds the "
                        "game program and its WTF and Interface folders, for example "
                        "...\\World of Warcraft\\_forever_")
    cfg = {"wow_dir": str(wow_dir), "pc_name": safe_name(pc_name or socket.gethostname()), "storage": storage}
    for key, value, default, name, what in (("wtf_dir", wtf, wow_dir / "WTF", "WTF", "settings"),
                                            ("addons_dir", addons, wow_dir / "Interface" / "AddOns", "AddOns", "addons")):
        chosen = custom_folder(value, default, name, what)
        if chosen:
            cfg[key] = chosen
    if storage == "webdav":
        cfg["webdav"] = {"url": webdav["url"].strip().rstrip("/"), "user": webdav.get("user", ""),
                         "password": webdav.get("password", ""), "pinned_cert": webdav.get("pinned_cert", "")}
        cfg["cloud_dir"] = str(WEBDAV_CACHE)
        remote_pull(cfg)  # proves the address, user name and password work
    else:
        cloud_dir = Path(str(cloud)).expanduser().absolute()
        if not str(cloud).strip() or not cloud_dir.is_dir():
            raise SyncError(f"The backup folder doesn't exist: {cloud}")
        cfg["cloud_dir"] = str(cloud_dir)
        (cloud_dir / CLOUD_SUBDIR / "snapshots").mkdir(parents=True, exist_ok=True)
    first_pc = not shared_file(cfg).exists()
    apply_shared(cfg)
    for key, value in (options or {}).items():
        if value is not None:
            cfg[key] = max(1, int(value)) if key == "keep" else bool(value)
    save_shared(cfg)
    close_session(cfg)
    save_json(CONFIG_FILE, {k: v for k, v in cfg.items() if k not in SHARED_DEFAULTS and not k.startswith("_")})
    try:
        os.chmod(CONFIG_FILE, 0o600)  # it may hold the NAS password
    except OSError:
        pass
    if addon:
        install_addon(addons_dir(cfg))
    return cfg, first_pc


def cmd_setup(args):
    print("SyncForever setup\n")
    old = load_json(CONFIG_FILE, {})
    interactive = sys.stdin.isatty()

    wow = args.wow or old.get("wow_dir")
    if not args.wow:
        found = detect_wow_dirs()
        if found:
            print("Game folders found:")
            for p in found:
                print(f"  {p}")
            wow = wow or str(found[0])
        wow = ask("Game folder (the one that contains WTF and Interface, e.g. ...\\World of Warcraft\\_forever_)", wow)
    if wow and Path(wow).is_dir() and not (Path(wow) / "WTF").is_dir() and not (Path(wow) / "Interface").is_dir():
        print("Note: no WTF or Interface folder in there yet. That's normal before the game's first run; "
              "otherwise double-check the folder.")

    storage = "webdav" if args.webdav_url else "folder" if args.cloud else old.get("storage", "folder")
    if not args.webdav_url and not args.cloud and interactive:
        storage = ask_choice("\nWhere should backups be stored?", [
            ("folder", "A folder: a cloud drive (OneDrive, Google Drive, Dropbox, Synology Drive) or a network share"),
            ("webdav", "My own NAS or private cloud over WebDAV (Synology, Nextcloud...)"),
        ])
    cloud, webdav = args.cloud or old.get("cloud_dir"), dict(old.get("webdav") or {})
    if storage == "webdav":
        webdav["url"] = args.webdav_url or ask("NAS WebDAV address including the folder, "
                                               "e.g. https://mynas.example.com:5006/home/WoW", webdav.get("url"))
        webdav["user"] = args.webdav_user or ask("NAS user name", webdav.get("user"))
        webdav["password"] = (args.webdav_password or os.environ.get("SYNCFOREVER_WEBDAV_PASSWORD")
                              or (getpass.getpass("NAS password: ") if interactive else webdav.get("password", "")))
        if args.webdav_trust:
            webdav["pinned_cert"], fingerprint = fetch_certificate(webdav["url"])
            print(f"Trusting the NAS certificate with SHA-256 fingerprint:\n  {fingerprint}")
    elif not args.cloud:
        found = detect_cloud_dirs()
        if found:
            print("\nCloud drive folders found:")
            for p in found:
                print(f"  {p}")
            cloud = cloud or str(found[0])
        if old.get("storage") == "webdav":
            cloud = str(found[0]) if found else ""
        cloud = ask("Folder to store backups in (any folder your cloud app keeps synced, or a network share)", cloud)

    name = args.name or old.get("pc_name") or ask("\nA name for this PC", safe_name(socket.gethostname()))
    flag = lambda value: None if not value else value == "on"
    options = {"keep": args.keep, "include_config_wtf": flag(args.graphics), "include_addons": flag(args.addons),
               "include_addon_settings": flag(args.addon_settings), "include_game_settings": flag(args.game_settings)}
    cfg, first_pc = save_setup(wow, storage, cloud, webdav, name, options, addon=not args.no_addon,
                               wtf=args.wtf_dir if args.wtf_dir is not None else old.get("wtf_dir"),
                               addons=args.addons_dir if args.addons_dir is not None else old.get("addons_dir"))

    if first_pc and interactive:
        questions = {"include_config_wtf": "Also sync graphics and display settings (resolution, quality, sound)? "
                                           "Say no if your PCs have different monitors or hardware",
                     "include_addons": "Also sync the addons themselves, not just their settings? Backups get much larger"}
        for key, question in questions.items():
            if options[key] is None:
                cfg[key] = ask(f"\n{question} (y/n)", "n").lower().startswith("y")
        save_shared(cfg)
        close_session(cfg)
    print()
    print_options(cfg)
    if not first_pc:
        print("(Options are shared by all your PCs; change them with the 'set' command.)")
    print(f"\nSaved settings -> {CONFIG_FILE}")
    print(f"Backups are stored in {storage_label(cfg)}")
    if snapshot_count(cfg):
        print(f"\nFound {snapshot_count(cfg)} existing backup(s). Run 'sync' to bring them onto this PC.")
    else:
        print("\nNo backups yet. Run 'sync' (with the game closed) to make the first one.")


COMMANDS = {"sync": cmd_sync, "play": cmd_play, "backup": cmd_backup, "restore": cmd_restore, "list": cmd_list,
            "status": cmd_status, "keep": cmd_keep, "options": cmd_options, "set": cmd_set,
            "undo": cmd_undo, "watch": cmd_watch}


def run(command, args):
    """Run one command with the storage opened before and uploaded after."""
    cfg = open_session(need_all=command == "list" or (command == "restore" and getattr(args, "pick", False)))
    try:
        COMMANDS[command](cfg, args)
    finally:
        close_session(cfg)


def main():
    parser = argparse.ArgumentParser(prog="syncforever", description=__doc__.split("\n\n")[0])
    sub = parser.add_subparsers(dest="command")

    p = sub.add_parser("setup", help="choose the game folder and where backups go on this PC")
    p.add_argument("--wow", help="game folder (contains WTF and Interface)")
    p.add_argument("--cloud", help="folder for backups (cloud drive folder or network share)")
    p.add_argument("--webdav-url", help="store backups on a NAS instead, e.g. https://nas:5006/home/WoW")
    p.add_argument("--webdav-user", help="NAS user name")
    p.add_argument("--webdav-password", help="NAS password (or set SYNCFOREVER_WEBDAV_PASSWORD, or be asked)")
    p.add_argument("--webdav-trust", action="store_true",
                   help="trust the certificate the NAS presents now (for self-signed certificates)")
    p.add_argument("--name", help="name for this PC")
    p.add_argument("--no-addon", action="store_true", help="don't install the in-game addon")
    p.add_argument("--keep", type=int, help=f"how many backups to keep (default {DEFAULT_KEEP})")
    p.add_argument("--graphics", choices=("on", "off"), help="also sync graphics/display settings (Config.wtf)")
    p.add_argument("--addons", choices=("on", "off"), help="also sync the addons themselves")
    p.add_argument("--addon-settings", choices=("on", "off"), help="sync addon settings (on by default)")
    p.add_argument("--game-settings", choices=("on", "off"), help="sync keybinds, macros and interface options (on by default)")
    p.add_argument("--wtf-dir", help="settings folder, if it is not WTF inside the game folder ('' for standard)")
    p.add_argument("--addons-dir", help="addons folder, if it is not Interface/AddOns inside the game folder")
    p = sub.add_parser("keep", help="set how many backups to keep, e.g. 'keep 14'")
    p.add_argument("count", type=int)
    sub.add_parser("options", help="show the sync options")
    p = sub.add_parser("set", help="choose what to sync: set addon-settings|game-settings|graphics|addon-files on|off")
    p.add_argument("option")
    p.add_argument("value")

    def common(p):
        return p

    for name, text in (("sync", "back up or restore, whichever is needed"),
                       ("play", "sync, start the game, and back up when you quit")):
        p = common(sub.add_parser(name, help=text))
        p.add_argument("--prefer", choices=("cloud", "local"),
                       help="which side wins if both changed (otherwise you are asked)")
        if name == "play":
            p.add_argument("--no-launch", action="store_true", help="don't start the game; wait for you to start it")
    common(sub.add_parser("backup", help="upload this PC's settings as a new backup"))
    p = common(sub.add_parser("restore", help="replace this PC's settings with a backup"))
    p.add_argument("--pick", action="store_true", help="choose an older backup instead of the newest")
    sub.add_parser("list", help="show the backups")
    sub.add_parser("status", help="show what would be synced")
    sub.add_parser("gui", help="open the window")
    sub.add_parser("undo", help="put back this PC's settings from before the last restore")
    p = sub.add_parser("watch", help="the game is already running: back up when it closes")
    p.set_defaults(prefer=None, no_launch=True)
    sub.add_parser("selftest", help="check that SyncForever works on this PC, without touching the game")

    args = parser.parse_args()
    try:
        if args.command == "setup":
            cmd_setup(args)
        elif args.command == "selftest":
            cmd_selftest(args)
        elif args.command == "gui":
            import syncforever_gui
            syncforever_gui.main()
        elif args.command is None:
            parser.print_help()
        else:
            run(args.command, args)
    except SyncError as err:
        print(f"\n{err}")
        return 1
    except KeyboardInterrupt:
        print("\nStopped.")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
