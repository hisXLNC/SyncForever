#!/usr/bin/env python3
"""Self-test for SyncForever.

Everything happens in a temporary folder with pretend game folders. The real game,
the real settings and the real backups are never read or written.

Run with:  python tests/test_syncforever.py     (or:  SyncForever.bat selftest)
"""
import argparse
import base64
import io
import json
import os
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import zipfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import syncforever as cs  # noqa: E402

ACCOUNT = "WTF/Account/MYACCOUNT"
SAVED = ACCOUNT + "/SavedVariables"


def tree(folder):
    """Every file under a folder with its exact content."""
    folder = Path(folder)
    if not folder.exists():
        return {}
    return {p.relative_to(folder).as_posix(): p.read_bytes() for p in sorted(folder.rglob("*")) if p.is_file()}


def without_status(files):
    """A WTF tree minus SyncForever's own status note, which it is allowed to write."""
    return {k: v for k, v in files.items() if not k.endswith("SavedVariables/SyncForever.lua")}


class PC:
    def __init__(self, base, name):
        self.name = name
        self.home = base / f"home-{name}"
        self.game = base / f"pc-{name}" / "World of Warcraft" / "_forever_"
        self.wtf = self.game / "WTF"

    def write(self, rel, content):
        path = self.game / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content if isinstance(content, bytes) else content.encode("utf-8"))
        return path

    def read(self, rel):
        return (self.game / rel).read_text(encoding="utf-8")

    def install_game(self):
        """A pretend install with settings plus things SyncForever must never touch."""
        self.write("Wow.exe.txt", "pretend game program")
        self.write("Interface/AddOns/Bartender/Bartender.lua", "-- addon code " + self.name)
        self.write("Cache/ADB/enUS/data.bin", b"\x00\x01cache")
        self.write("Screenshots/shot.jpg", b"\xff\xd8jpeg")
        self.write("Logs/Client.log", "log")
        self.write("WTF/Config.wtf", f'SET gxWindowedResolution "{self.name}"\n')
        self.write(SAVED + "/Bartender.lua", f"BartenderDB = {{ pc = \"{self.name}\" }}\n")
        self.write(SAVED + "/Bartender.lua.bak", "old copy")
        self.write(ACCOUNT + "/bindings-cache.wtf", "bind W MOVEFORWARD\n")
        self.write(ACCOUNT + "/macros-cache.txt", "MACRO 1 \"Heal\"\n/cast Heal\nEND\n")
        self.write(ACCOUNT + "/Ragnar\u00f6s/Th\u00f6rgrim/SavedVariables/Details.lua", "DetailsDB = {}\n")
        self.write(ACCOUNT + "/Ragnar\u00f6s/Th\u00f6rgrim/layout-local.txt", "")
        self.write(SAVED + "/Binary.lua", bytes(range(256)) * 40)

    def outside_settings(self):
        """Everything in the game folder except the WTF settings folder."""
        return {k: v for k, v in tree(self.game).items() if not k.startswith("WTF/")}


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="cs-selftest-"))
        self.cloud = self.tmp / "cloud drive"
        self.cloud.mkdir()
        self.processes = [(1, "explorer.exe"), (2, "chrome.exe")]
        self.saved = {name: getattr(cs, name) for name in (
            "APP_DIR", "CONFIG_FILE", "STATE_FILE", "LOCAL_BACKUPS", "WEBDAV_CACHE", "SETTLE_SECONDS",
            "list_processes", "CHOICE_HANDLER", "IS_WINDOWS", "IS_MAC", "CANCEL")}
        cs.SETTLE_SECONDS = 0
        cs.list_processes = lambda: list(self.processes)
        self.questions = []
        cs.CHOICE_HANDLER = self.unexpected_question
        self.out = io.StringIO()
        self.real_stdout = sys.stdout
        sys.stdout = self.out

    def tearDown(self):
        sys.stdout = self.real_stdout
        for name, value in self.saved.items():
            setattr(cs, name, value)
        for path in self.tmp.rglob("*"):
            try:
                os.chmod(path, stat.S_IRWXU)
            except OSError:
                pass
        shutil.rmtree(self.tmp, ignore_errors=True)

    def unexpected_question(self, prompt, options):
        self.fail(f"SyncForever asked a question when none was expected: {prompt}")

    def answer(self, key):
        def handler(prompt, options):
            self.questions.append(prompt)
            for value, _ in options:
                if value == key:
                    return value
            self.fail(f"no option {key!r} in {options!r}")
        cs.CHOICE_HANDLER = handler

    def use(self, pc):
        cs.APP_DIR = pc.home
        cs.CONFIG_FILE = pc.home / "config.json"
        cs.STATE_FILE = pc.home / "state.json"
        cs.LOCAL_BACKUPS = pc.home / "local-backups"
        cs.WEBDAV_CACHE = pc.home / "webdav-cache"

    def make_pc(self, name, install=True, setup=True):
        pc = PC(self.tmp, name)
        pc.game.mkdir(parents=True)
        (pc.game / "Forever.exe").write_text("pretend game program")
        if install:
            pc.install_game()
        if setup:
            self.use(pc)
            cs.save_setup(pc.game, "folder", self.cloud, None, name, addon=False)
        return pc

    def run_cmd(self, pc, command, **kw):
        self.use(pc)
        args = dict(prefer=None, no_launch=True, pick=False)
        args.update(kw)
        cs.run(command, argparse.Namespace(**args))

    def snapshots(self):
        return sorted((self.cloud / cs.CLOUD_SUBDIR / "snapshots").glob("*.zip"))

    def game_on(self, name="Wow.exe"):
        self.processes = [(1, "explorer.exe"), (4321, name if cs.IS_WINDOWS else f"/games/wine C:\\WoW\\{name}")]

    def game_off(self):
        self.processes = [(1, "explorer.exe")]


# ====================================================================== the game is running

class GameRunningTests(Base):
    """Nothing may be read into a backup or written to the game while WoW runs."""

    def prepared(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question
        a.write(SAVED + "/Bartender.lua", "BartenderDB = { changed = true }\n")
        self.run_cmd(a, "sync")           # a newer backup now waits for B
        b.write(SAVED + "/Other.lua", "local edit on B\n")
        return a, b

    def assert_refused(self, pc, command, **kw):
        cloud_before, game_before, home_before = tree(self.cloud), tree(pc.game), tree(pc.home)
        with self.assertRaises(cs.SyncError) as caught:
            self.run_cmd(pc, command, **kw)
        self.assertIn("running", str(caught.exception).lower())
        self.assertEqual(tree(self.cloud), cloud_before, f"{command}: backups changed while the game was running")
        self.assertEqual(tree(pc.game), game_before, f"{command}: game files changed while the game was running")
        self.assertEqual(tree(pc.home), home_before, f"{command}: sync records changed while the game was running")

    def test_every_command_refuses_while_game_runs(self):
        a, b = self.prepared()
        self.game_on()
        for command, kw in (("sync", {}), ("sync", {"prefer": "cloud"}), ("sync", {"prefer": "local"}),
                            ("backup", {}), ("restore", {}), ("restore", {"pick": True}), ("undo", {}),
                            ("play", {})):
            with self.subTest(command=command, **kw):
                self.assert_refused(b, command, **kw)

    def test_refuses_when_it_cannot_tell_whether_game_runs(self):
        a, b = self.prepared()

        def broken():
            raise cs.SyncError("Couldn't check whether WoW is running")
        cs.list_processes = broken
        for command in ("sync", "backup", "restore", "undo"):
            with self.subTest(command=command):
                before = (tree(self.cloud), tree(b.game))
                with self.assertRaises(cs.SyncError):
                    self.run_cmd(b, command)
                self.assertEqual((tree(self.cloud), tree(b.game)), before)

    def test_there_is_no_override(self):
        parser_source = Path(cs.__file__).read_text(encoding="utf-8")
        self.assertNotIn("--force", parser_source)

    def test_game_starting_during_backup_discards_that_backup(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        a.write(SAVED + "/Bartender.lua", "newer\n")
        before = (tree(self.cloud), tree(a.home))
        real = cs.write_snapshot

        def game_starts_meanwhile(*args, **kw):
            result = real(*args, **kw)
            self.game_on()
            return result
        cs.write_snapshot = game_starts_meanwhile
        try:
            with self.assertRaises(cs.SyncError):
                self.run_cmd(a, "sync")
        finally:
            cs.write_snapshot = real
        self.assertEqual((tree(self.cloud), tree(a.home)), before)

    def test_settings_changing_during_backup_discards_that_backup(self):
        a = self.make_pc("A")
        real = cs.write_snapshot

        def file_changes_meanwhile(*args, **kw):
            result = real(*args, **kw)
            a.write(SAVED + "/Bartender.lua", "written by something else\n")
            return result
        cs.write_snapshot = file_changes_meanwhile
        try:
            with self.assertRaises(cs.SyncError):
                self.run_cmd(a, "sync")
        finally:
            cs.write_snapshot = real
        self.assertEqual(self.snapshots(), [])

    def test_game_starting_just_before_restore_writes_changes_nothing(self):
        a, b = self.prepared()
        b_before = tree(b.game)
        real = cs.write_snapshot

        def game_starts_after_safety_copy(*args, **kw):
            result = real(*args, **kw)
            self.game_on()
            return result
        cs.write_snapshot = game_starts_after_safety_copy
        try:
            with self.assertRaises(cs.SyncError):
                self.run_cmd(b, "sync", prefer="cloud")
        finally:
            cs.write_snapshot = real
        self.assertEqual(tree(b.game), b_before)

    def test_waits_for_just_saved_settings_to_settle(self):
        a = self.make_pc("A")
        cs.SETTLE_SECONDS = 2
        a.write(SAVED + "/Bartender.lua", "just written by the exiting game\n")
        started = time.time()
        self.run_cmd(a, "sync")
        self.assertGreaterEqual(time.time() - started, 1.0)
        self.assertEqual(len(self.snapshots()), 1)

    def test_watch_backs_up_only_after_game_closes(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        a.write(SAVED + "/Bartender.lua", "changed in game\n")
        self.game_on()

        class FastCancel:
            def clear(self):
                pass

            def wait(self, seconds):
                time.sleep(0.05)
                return False
        cs.CANCEL = FastCancel()
        seen = []
        real = cs.do_backup

        def recording(cfg, *args, **kw):
            seen.append(cs.find_game_process(Path(cfg["wow_dir"])))
            return real(cfg, *args, **kw)
        cs.do_backup = recording
        threading.Timer(0.5, self.game_off).start()
        try:
            self.run_cmd(a, "watch")
        finally:
            cs.do_backup = real
        self.assertEqual(seen, [None], "the backup must run exactly once, after the game closed")
        self.assertEqual(len(self.snapshots()), 2)


class DetectionTests(Base):
    def find(self, names, windows, game=None):
        cs.IS_WINDOWS, cs.IS_MAC = windows, False
        game = game or self.tmp / "World of Warcraft" / "_forever_"
        game.mkdir(parents=True, exist_ok=True)
        return cs.find_game_process(game, [(100 + i, n) for i, n in enumerate(names)])

    def test_windows_game_names_are_detected(self):
        for name in ("Wow.exe", "WOW.EXE", "WowClassic.exe", "WowForever.exe", "Wow-64.exe", "WowT.exe", "wow"):
            with self.subTest(name=name):
                self.assertTrue(self.find(["explorer.exe", name], windows=True))

    def test_windows_unusual_exe_in_game_folder_is_detected(self):
        game = self.tmp / "World of Warcraft" / "_forever_"
        game.mkdir(parents=True)
        (game / "Forever.exe").write_text("x")
        self.assertTrue(self.find(["Forever.exe"], windows=True, game=game))

    def test_windows_other_programs_are_not_the_game(self):
        for name in ("explorer.exe", "chrome.exe", "Battle.net.exe", "Agent.exe", "WowUp.exe", "WowUp-CF.exe",
                     "BlizzardError.exe", "python.exe", "CurseForge.exe", "wowhead_client.exe"):
            with self.subTest(name=name):
                self.assertIsNone(self.find([name], windows=True))

    def test_tasklist_output_is_parsed(self):
        sample = ('"System Idle Process","0","Services","0","8 K"\r\n'
                  '"Wow.exe","18332","Console","1","2,345,678 K"\r\n'
                  '"Battle.net.exe","7720","Console","1","151,040 K"\r\n\r\n')
        names = cs.parse_tasklist(sample)
        self.assertEqual(names, ["System Idle Process", "Wow.exe", "Battle.net.exe"])
        self.assertEqual(self.find(names, windows=True), "Wow.exe")
        self.assertEqual(cs.parse_tasklist("ERROR: Access denied\r\n"), [])

    def test_mac_and_linux_commands_are_detected(self):
        game = self.tmp / "World of Warcraft" / "_forever_"
        for command in (f"{game}/World of Warcraft.app/Contents/MacOS/World of Warcraft",
                        "/Applications/World of Warcraft/_retail_/World of Warcraft.app/Contents/MacOS/World of Warcraft",
                        "/usr/bin/wine C:\\Program Files (x86)\\World of Warcraft\\_forever_\\Wow.exe",
                        "Z:\\games\\WowClassic.exe -launch"):
            with self.subTest(command=command):
                self.assertTrue(self.find(["/sbin/init", command], windows=False, game=game))
        for command in ("/usr/bin/firefox", "/Applications/Battle.net.app/Contents/MacOS/Battle.net",
                        "/opt/WowUp/wowup --no-sandbox", f"/bin/bash -c ls {game}; echo Wow.exe",
                        "-zsh -c cat /games/Wow.exe.log"):
            with self.subTest(command=command):
                self.assertIsNone(self.find([command], windows=False, game=game))

    def test_own_process_is_not_mistaken_for_the_game(self):
        cs.IS_WINDOWS = False
        game = self.tmp / "g" / "_forever_"
        game.mkdir(parents=True)
        self.assertIsNone(cs.find_game_process(game, [(os.getpid(), f"python syncforever.py setup --wow {game}")]))

    def test_empty_process_list_counts_as_unknown(self):
        cs.list_processes = self.saved["list_processes"]
        real_run = subprocess.run
        subprocess.run = lambda *a, **k: subprocess.CompletedProcess(a, 1, "", "")
        try:
            with self.assertRaises(cs.SyncError):
                cs.list_processes()
            self.assertTrue(cs.game_running(self.tmp))
        finally:
            subprocess.run = real_run

    def test_a_real_running_program_in_the_game_folder_is_detected(self):
        """Starts a harmless program named Wow.exe from a pretend game folder and looks for it for real."""
        cs.list_processes = self.saved["list_processes"]
        game = self.tmp / "World of Warcraft" / "_forever_"
        game.mkdir(parents=True)
        fake = game / "Wow.exe"
        if os.name == "nt":
            source = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32" / "ping.exe"
            command = [str(fake), "-n", "30", "127.0.0.1"]
        else:
            source = Path(shutil.which("sleep") or "/bin/sleep")
            command = [str(fake), "30"]
        if not source.exists():
            self.skipTest("no harmless program available to stand in for the game")
        try:
            shutil.copyfile(source, fake)
            os.chmod(fake, stat.S_IRWXU)
        except OSError:
            self.skipTest("the stand-in program could not be copied on this PC")
        self.assertIsNone(cs.find_game_process(game), "nothing is running yet")
        try:
            proc = subprocess.Popen(command, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        except OSError:
            self.skipTest("the stand-in program could not be started on this PC")
        try:
            time.sleep(1.0)
            if proc.poll() is not None:
                self.skipTest("the stand-in program exited immediately on this PC")
            self.assertTrue(cs.find_game_process(game), "a running Wow.exe was not detected")
            self.assertTrue(cs.game_running(game))
        finally:
            proc.kill()
            proc.wait()
        time.sleep(0.5)
        self.assertIsNone(cs.find_game_process(game), "still reported as running after it was closed")


# ====================================================================== what is copied

class BackupContentTests(Base):
    def test_backup_holds_settings_and_nothing_else(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        with zipfile.ZipFile(self.snapshots()[0]) as zf:
            names = set(zf.namelist()) - {cs.MANIFEST}
            self.assertIsNone(zf.testzip())
        expected = {k for k in tree(a.game) if k.startswith("WTF/") and not k.endswith(".bak")
                    and k != "WTF/Config.wtf" and not k.endswith("SyncForever.lua")}
        self.assertEqual(names, expected)

    def test_backup_never_changes_the_game_folder(self):
        a = self.make_pc("A")
        before = tree(a.game)
        self.run_cmd(a, "sync")
        self.assertEqual(without_status(tree(a.game)), before)
        self.assertEqual(a.outside_settings(), {k: v for k, v in before.items() if not k.startswith("WTF/")})

    def test_status_note_is_valid_and_only_in_account_folders(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        notes = [k for k in tree(a.game) if k.endswith("SyncForever.lua") and k.startswith("WTF/")]
        self.assertEqual(notes, [SAVED + "/SyncForever.lua"])
        text = a.read(notes[0])
        self.assertRegex(text, r'^SyncForeverDB = \{\n(\t\["\w+"\] = (\d+|"[\w-]*"),\n)+\}\n$')

    def test_roundtrip_is_byte_identical(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        a.write(SAVED + "/Big.lua", os.urandom(300_000))
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        skip = lambda files: {k: v for k, v in without_status(files).items()
                              if not k.endswith(".bak") and k != "Config.wtf"}
        self.assertEqual(skip(tree(b.wtf)), skip(tree(a.wtf)))
        self.assertIn(f"Account/MYACCOUNT/Ragnar\u00f6s/Th\u00f6rgrim/layout-local.txt", tree(b.wtf))

    def test_every_backup_carries_its_date_and_time(self):
        import re
        from datetime import datetime, timezone
        a, b = self.make_pc("A"), self.make_pc("B")
        started = time.time()
        self.run_cmd(a, "sync")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        made = self.snapshots() + sorted((b.home / "local-backups").glob("*.zip"))
        self.assertEqual(len(made), 2, "one backup in the cloud folder and one safety copy on B")
        for snap in made:
            self.assertRegex(snap.name, r"^\d{8}-\d{6}_[AB]\.zip$")
            in_name = datetime.strptime(snap.name[:15], "%Y%m%d-%H%M%S").replace(tzinfo=timezone.utc).timestamp()
            manifest = cs.read_manifest(snap)
            for stamp in (in_name, manifest["time"], snap.stat().st_mtime):
                self.assertLess(abs(stamp - started), 30, f"{snap.name}: date and time don't match the clock")
            self.assertRegex(manifest["made_utc"], r"^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC$")
            self.assertRegex(manifest["made_local"], r"^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}$")
        self.out.truncate(0)
        self.run_cmd(a, "list")
        self.run_cmd(a, "status")
        today = datetime.now().strftime("%Y-%m-%d")
        self.assertGreaterEqual(len(re.findall(today + r" \d\d:\d\d", self.out.getvalue())), 2)

    def test_syncing_twice_changes_nothing(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        game, cloud = tree(a.game), tree(self.cloud)
        for _ in range(3):
            self.run_cmd(a, "sync")
        self.assertEqual(tree(a.game), game)
        self.assertEqual(tree(self.cloud), cloud)

    def test_setup_installs_the_addon_and_nothing_else(self):
        a = self.make_pc("A", setup=False)
        before = tree(a.game)
        self.use(a)
        cs.save_setup(a.game, "folder", self.cloud, None, "A")
        after = tree(a.game)
        added = set(after) - set(before)
        self.assertEqual(added, {"Interface/AddOns/SyncForever/SyncForever.toc",
                                 "Interface/AddOns/SyncForever/SyncForever.lua"})
        self.assertEqual({k: after[k] for k in before}, before)

    def test_addon_folder_is_complete(self):
        addon = Path(cs.__file__).resolve().parent / "addon" / cs.ADDON_NAME
        toc = (addon / f"{cs.ADDON_NAME}.toc").read_text(encoding="utf-8")
        self.assertIn("## SavedVariables: SyncForeverDB", toc)
        for line in toc.splitlines():
            if line.strip() and not line.startswith("#"):
                self.assertTrue((addon / line.strip()).is_file(), f"{line} is listed in the .toc but missing")


# ====================================================================== restoring

class RestoreSafetyTests(Base):
    def two_pcs(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        return a, b

    def test_restore_touches_only_the_settings_folder(self):
        a, b = self.two_pcs()
        outside, config, bak = b.outside_settings(), b.read("WTF/Config.wtf"), b.read(SAVED + "/Bartender.lua.bak")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        self.assertEqual(b.outside_settings(), outside, "files outside WTF were changed")
        self.assertEqual(b.read("WTF/Config.wtf"), config, "graphics settings were changed with the option off")
        self.assertEqual(b.read(SAVED + "/Bartender.lua.bak"), bak)
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), a.read(SAVED + "/Bartender.lua"))
        self.assertFalse(list(b.game.rglob("*.syncforever-tmp")), "temporary files were left behind")
        self.assertFalse(list(b.game.rglob("*.partial")))

    def test_new_pc_with_its_own_settings_is_asked_first(self):
        a, b = self.two_pcs()
        before = tree(b.game)
        self.answer("skip")
        self.run_cmd(b, "sync")
        self.assertEqual(len(self.questions), 1)
        self.assertEqual(tree(b.game), before)

    def test_unsynced_local_changes_are_never_overwritten_silently(self):
        a, b = self.two_pcs()
        self.answer("cloud")
        self.run_cmd(b, "sync")
        a.write(SAVED + "/Bartender.lua", "from A\n")
        self.run_cmd(a, "sync")
        b.write(SAVED + "/Bartender.lua", "from B, not backed up\n")
        self.questions.clear()
        self.answer("skip")
        self.run_cmd(b, "sync")
        self.assertEqual(len(self.questions), 1)
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), "from B, not backed up\n")
        self.answer("local")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question
        self.run_cmd(a, "sync")
        self.assertEqual(a.read(SAVED + "/Bartender.lua"), "from B, not backed up\n")

    def test_lost_sync_record_leads_to_a_question_not_an_overwrite(self):
        a, b = self.two_pcs()
        self.answer("cloud")
        self.run_cmd(b, "sync")
        a.write(SAVED + "/Bartender.lua", "from A\n")
        self.run_cmd(a, "sync")
        b.write(SAVED + "/Bartender.lua", "precious\n")
        (b.home / "state.json").write_text("{ not json", encoding="utf-8")
        self.questions.clear()
        self.answer("skip")
        self.run_cmd(b, "sync")
        self.assertEqual(len(self.questions), 1)
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), "precious\n")

    def test_current_settings_are_saved_before_any_restore_and_undo_brings_them_back(self):
        a, b = self.two_pcs()
        original = without_status(tree(b.wtf))
        self.answer("cloud")
        self.run_cmd(b, "sync")
        self.assertNotEqual(without_status(tree(b.wtf)), original)
        self.assertEqual(len(list((b.home / "local-backups").glob("*.zip"))), 1)
        cs.CHOICE_HANDLER = self.unexpected_question
        self.run_cmd(b, "undo")
        self.assertEqual(without_status(tree(b.wtf)), original)
        self.run_cmd(b, "sync")   # must not flip back to A's settings
        self.assertEqual(without_status(tree(b.wtf)), original)

    def test_interrupted_restore_can_be_undone_completely(self):
        a, b = self.two_pcs()
        a.write(ACCOUNT + "/extra-one.txt", "1")
        a.write(ACCOUNT + "/extra-two.txt", "2")
        self.run_cmd(a, "sync")
        original = without_status(tree(b.wtf))
        real, calls = shutil.copyfileobj, []

        def fails_midway(src, dst, *args):
            if str(getattr(dst, "name", "")).endswith(".syncforever-tmp"):
                calls.append(1)
            if len(calls) == 3:
                raise RuntimeError("power cut")
            return real(src, dst, *args)
        shutil.copyfileobj = fails_midway
        try:
            with self.assertRaises(RuntimeError):
                self.run_cmd(b, "sync", prefer="cloud")
        finally:
            shutil.copyfileobj = real
        self.assertNotEqual(without_status(tree(b.wtf)), original, "the test should have left a half-done restore")
        self.run_cmd(b, "undo")
        restored = {k: v for k, v in without_status(tree(b.wtf)).items() if not k.endswith(".syncforever-tmp")}
        self.assertEqual(restored, original)

    def test_restoring_an_older_backup_sticks(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        a.write(SAVED + "/Bartender.lua", "version two\n")
        self.run_cmd(a, "sync")
        oldest = self.snapshots()[0]

        def pick_oldest(prompt, options):
            for _, label in options:   # every choice must show a full date and time
                self.assertRegex(label, r"\b\d{1,2} [A-Z][a-z]{2} \d{4}, \d\d:\d\d:\d\d\b")
            self.assertEqual(len(options), 2)
            return [value for value, _ in options if value == oldest][0]
        cs.CHOICE_HANDLER = pick_oldest
        self.run_cmd(a, "restore", pick=True)
        cs.CHOICE_HANDLER = self.unexpected_question
        self.assertIn('pc = "A"', a.read(SAVED + "/Bartender.lua"))
        self.run_cmd(a, "sync")
        self.assertIn('pc = "A"', a.read(SAVED + "/Bartender.lua"))

    def test_files_removed_on_one_pc_are_removed_on_the_other(self):
        a, b = self.two_pcs()
        self.answer("cloud")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question
        (a.game / ACCOUNT / "macros-cache.txt").unlink()
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        self.assertFalse((b.game / ACCOUNT / "macros-cache.txt").exists())
        self.assertTrue((b.game / SAVED / "Bartender.lua.bak").exists())

    def test_read_only_files_are_respected(self):
        a, b = self.two_pcs()
        self.answer("cloud")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question
        locked = b.game / ACCOUNT / "bindings-cache.wtf"
        locked.write_text("my locked binds\n", encoding="utf-8")
        self.run_cmd(b, "sync")
        os.chmod(locked, stat.S_IREAD)
        self.run_cmd(a, "sync")
        a.write(ACCOUNT + "/bindings-cache.wtf", "binds from A\n")
        a.write(SAVED + "/Bartender.lua", "new from A\n")
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        self.assertEqual(locked.read_text(encoding="utf-8"), "my locked binds\n")
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), "new from A\n")
        self.assertIn("read-only", self.out.getvalue())

    def test_missing_backup_folder_changes_nothing(self):
        a, b = self.two_pcs()
        before = tree(b.game)
        shutil.rmtree(self.cloud)
        with self.assertRaises((cs.SyncError, OSError)):
            self.run_cmd(b, "restore")
        self.assertEqual(tree(b.game), before)


class RestoreDestinationTests(Base):
    """Restored files must land in this PC's settings folder and nowhere else."""

    def test_every_file_lands_exactly_where_the_game_reads_it(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        self.run_cmd(a, "sync")
        everything_before = set(tree(self.tmp))
        self.run_cmd(b, "sync")
        with zipfile.ZipFile(self.snapshots()[-1]) as zf:
            entries = {n: zf.read(n) for n in zf.namelist() if n != cs.MANIFEST}
        self.assertTrue(entries)
        for name, data in entries.items():
            landed = b.game / name            # "WTF/Account/..." inside B's own game folder
            self.assertTrue(landed.is_file(), f"{name} is missing from {b.game}")
            self.assertEqual(landed.read_bytes(), data)
        created = set(tree(self.tmp)) - everything_before
        allowed = ("pc-B/World of Warcraft/_forever_/WTF/", "home-B/")
        self.assertEqual([p for p in created if not p.startswith(allowed)], [],
                         "files were created outside B's settings folder")
        self.assertIn(str(b.game / "WTF"), self.out.getvalue(), "the restore should say where it put things")

    def test_restore_never_lands_in_another_pcs_or_the_old_folder(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        a_before = tree(a.game)
        moved = b.game.parent / "_forever_moved"
        self.answer("cloud")
        self.run_cmd(b, "sync")
        self.assertEqual(without_status(tree(a.game)), without_status(a_before))
        # B's game is moved; settings are pointed at the new place and restores must follow.
        cs.CHOICE_HANDLER = self.unexpected_question
        a.write(SAVED + "/Bartender.lua", "after the move\n")
        self.run_cmd(a, "sync")
        shutil.move(str(b.game), str(moved))
        with self.assertRaises(cs.SyncError) as caught:
            self.run_cmd(b, "sync")
        self.assertIn("missing", str(caught.exception))
        self.assertFalse(b.game.exists(), "a restore rebuilt the old game folder")
        self.use(b)
        cs.save_setup(moved, "folder", self.cloud, None, "B", addon=False)
        self.run_cmd(b, "sync")
        self.assertEqual((moved / SAVED / "Bartender.lua").read_text(), "after the move\n")
        self.assertFalse(b.game.exists())

    def test_missing_custom_folder_stops_everything(self):
        b = self.make_pc("B", setup=False)
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        elsewhere = self.tmp / "other drive" / "WTF"
        shutil.move(str(b.game / "WTF"), str(elsewhere))
        self.use(b)
        cs.save_setup(b.game, "folder", self.cloud, None, "B", addon=False, wtf=elsewhere)
        shutil.move(str(elsewhere.parent), str(self.tmp / "unplugged"))
        before = tree(self.tmp)
        for command in ("sync", "backup", "restore", "undo"):
            with self.subTest(command=command):
                with self.assertRaises(cs.SyncError):
                    self.run_cmd(b, command)
                self.assertEqual(tree(self.tmp), before)

    def test_a_folder_that_is_not_a_game_folder_is_refused(self):
        empty = self.tmp / "Downloads"
        empty.mkdir()
        pc = PC(self.tmp, "Z")
        self.use(pc)
        with self.assertRaises(cs.SyncError):
            cs.save_setup(empty, "folder", self.cloud, None, "Z", addon=False)
        self.assertEqual(tree(empty), {})
        b, a = self.make_pc("B"), self.make_pc("A")
        self.run_cmd(a, "sync")
        for item in list(b.game.iterdir()):
            shutil.rmtree(item) if item.is_dir() else item.unlink()
        with self.assertRaises(cs.SyncError):
            self.run_cmd(b, "sync")
        self.assertEqual(tree(b.game), {})

    def test_each_restored_file_is_checked_after_copying(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        original = without_status(tree(b.wtf))
        real = shutil.copyfileobj

        def writes_garbage(src, dst, *args):
            if str(getattr(dst, "name", "")).endswith("Bartender.lua.syncforever-tmp"):
                src.read()
                dst.write(b"disk fault")
                return None
            return real(src, dst, *args)
        shutil.copyfileobj = writes_garbage
        try:
            with self.assertRaises(cs.SyncError) as caught:
                self.run_cmd(b, "sync", prefer="cloud")
        finally:
            shutil.copyfileobj = real
        self.assertIn("intact", str(caught.exception))
        self.run_cmd(b, "undo")
        self.assertEqual(without_status(tree(b.wtf)), original)

    def test_backup_from_another_game_version_is_questioned(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        snap = self.snapshots()[-1]
        with zipfile.ZipFile(snap) as zf:
            entries = {n: zf.read(n) for n in zf.namelist()}
        manifest = json.loads(entries[cs.MANIFEST])
        self.assertEqual(manifest["game"], "_forever_")
        manifest["game"] = "_retail_"
        entries[cs.MANIFEST] = json.dumps(manifest).encode()
        with zipfile.ZipFile(snap, "w") as zf:
            for name, data in entries.items():
                zf.writestr(name, data)
        before = tree(b.game)
        self.answer("cancel")
        with self.assertRaises(cs.SyncError):
            self.run_cmd(b, "sync", prefer="cloud")
        self.assertEqual(len(self.questions), 1)
        self.assertIn("_retail_", self.questions[0])
        self.assertEqual(tree(b.game), before)
        self.answer("go")
        self.run_cmd(b, "sync", prefer="cloud")
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), a.read(SAVED + "/Bartender.lua"))


class BadBackupTests(Base):
    """A damaged or hostile backup file must never reach the game folder."""

    def plant(self, entries, manifest=True, name="29990101-000000_Evil.zip"):
        folder = self.cloud / cs.CLOUD_SUBDIR / "snapshots"
        folder.mkdir(parents=True, exist_ok=True)
        with zipfile.ZipFile(folder / name, "w") as zf:
            for arc, data in entries:
                zf.writestr(arc, data)
            if manifest:
                zf.writestr(cs.MANIFEST, json.dumps({"pc": "Evil", "time": int(time.time()), "hash": "x",
                                                     "roots": ["WTF", "AddOns"]}))
        return folder / name

    def assert_rejected(self, b):
        game, everything = tree(b.game), tree(self.tmp / "pc-B")
        for command, kw in (("sync", {"prefer": "cloud"}), ("restore", {})):
            with self.assertRaises(cs.SyncError):
                self.run_cmd(b, command, **kw)
            self.assertEqual(tree(b.game), game)
        self.assertEqual(tree(self.tmp / "pc-B"), everything)
        self.assertFalse((self.tmp / "evil.txt").exists())

    def test_paths_that_escape_the_settings_folder_are_refused(self):
        b = self.make_pc("B")
        for bad in ("WTF/../../evil.txt", "../evil.txt", "/evil.txt", "WTF/..\\..\\evil.txt", "C:/evil.txt",
                    "WTF/C:evil.txt", "Interface/AddOns/x.lua", "evil.txt", "WTF//evil.txt", "WTF/./x/../../../evil.txt",
                    "Data/evil.txt", "Wow.exe"):
            with self.subTest(path=bad):
                planted = self.plant([("WTF/ok.txt", "ok"), (bad, "evil")])
                self.assert_rejected(b)
                planted.unlink()

    def test_truncated_backup_is_refused(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        good = self.snapshots()[0]
        for cut in (10, 200, good.stat().st_size - 30):
            with self.subTest(cut=cut):
                bad = good.with_name("29990101-000000_Cut.zip")
                bad.write_bytes(good.read_bytes()[:cut])
                self.assert_rejected(b)
                bad.unlink()

    def test_corrupted_backup_is_refused(self):
        b = self.make_pc("B")
        planted = self.plant([("WTF/Account/X/SavedVariables/a.lua", "A" * 5000)])
        data = bytearray(planted.read_bytes())
        position = data.find(b"AAAA") + 100
        data[position:position + 8] = b"ZZZZZZZZ"
        planted.write_bytes(bytes(data))
        self.assert_rejected(b)

    def test_not_a_backup_at_all_is_refused(self):
        b = self.make_pc("B")
        folder = self.cloud / cs.CLOUD_SUBDIR / "snapshots"
        (folder / "29990101-000000_Junk.zip").write_text("this is not a zip file")
        self.assert_rejected(b)
        (folder / "29990101-000000_Junk.zip").unlink()
        planted = self.plant([("WTF/a.txt", "a")], manifest=False)
        self.assert_rejected(b)
        planted.unlink()
        self.plant([])
        self.assert_rejected(b)

    def test_backup_with_duplicate_names_is_refused(self):
        b = self.make_pc("B")
        self.plant([("WTF/Account/a.lua", "1"), ("WTF/Account/A.LUA", "2")])
        self.assert_rejected(b)

    def test_half_uploaded_files_are_ignored(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        self.run_cmd(a, "sync")
        folder = self.cloud / cs.CLOUD_SUBDIR / "snapshots"
        (folder / "29990101-000000_Other.partial").write_bytes(b"half a file")
        self.run_cmd(b, "sync")
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), a.read(SAVED + "/Bartender.lua"))


# ====================================================================== syncing between PCs

class SyncTests(Base):
    def test_changes_travel_both_ways(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        for source, target, text in ((b, a, "from B\n"), (a, b, "from A\n"), (b, a, "from B again\n")):
            source.write(SAVED + "/Bartender.lua", text)
            self.run_cmd(source, "sync")
            self.run_cmd(target, "sync")
            self.assertEqual(target.read(SAVED + "/Bartender.lua"), text)

    def test_backups_made_in_the_same_second_keep_their_order(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        for i in range(4):
            pc = (b, a)[i % 2]
            pc.write(SAVED + "/Bartender.lua", f"edit {i}\n")
            self.run_cmd(pc, "sync")
            self.run_cmd((a, b)[i % 2], "sync")
        names = [p.name for p in self.snapshots()]
        self.assertEqual(names, sorted(names))
        self.assertEqual(len(set(n[:15] for n in names)), len(names))
        self.assertEqual(a.read(SAVED + "/Bartender.lua"), b.read(SAVED + "/Bartender.lua"))

    def test_only_the_newest_backups_are_kept(self):
        a = self.make_pc("A")
        self.run_cmd(a, "keep", count=3)
        for i in range(6):
            a.write(SAVED + "/Bartender.lua", f"edit {i}\n")
            self.run_cmd(a, "sync")
        self.assertEqual(len(self.snapshots()), 3)
        with zipfile.ZipFile(self.snapshots()[-1]) as zf:
            self.assertEqual(zf.read(SAVED + "/Bartender.lua"), b"edit 5\n")
        with self.assertRaises(cs.SyncError):
            self.run_cmd(a, "keep", count=0)

    def test_graphics_option(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        self.run_cmd(a, "sync")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question
        self.assertIn('"B"', b.read("WTF/Config.wtf"))
        self.run_cmd(a, "set", option="graphics", value="on")
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        self.assertIn('"A"', b.read("WTF/Config.wtf"))
        self.run_cmd(b, "set", option="graphics", value="off")
        b.write("WTF/Config.wtf", "only for B\n")
        self.run_cmd(b, "sync")
        self.run_cmd(a, "sync")
        self.assertIn('"A"', a.read("WTF/Config.wtf"))

    def test_addons_option(self):
        a, b = self.make_pc("A"), self.make_pc("B", install=False)
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        self.assertFalse((b.game / "Interface").exists())
        self.run_cmd(a, "set", option="addons", value="on")
        self.run_cmd(a, "sync")
        self.run_cmd(b, "sync")
        self.assertEqual(b.read("Interface/AddOns/Bartender/Bartender.lua"), "-- addon code A")
        self.assertFalse((b.game / "Cache").exists())

    def test_the_status_note_never_triggers_a_sync(self):
        a = self.make_pc("A")
        self.run_cmd(a, "sync")
        a.write(SAVED + "/SyncForever.lua", "SyncForeverDB = { rewritten = true }\n")
        self.run_cmd(a, "sync")
        self.assertEqual(len(self.snapshots()), 1)

    def test_nothing_to_sync_is_reported_not_guessed(self):
        b = self.make_pc("B", install=False)
        with self.assertRaises(cs.SyncError):
            self.run_cmd(b, "sync")
        self.assertEqual(tree(b.game), {"Forever.exe": b"pretend game program"})


# ====================================================================== choosing what to sync

class ChoiceTests(Base):
    BINDS, ADDON, BLIZZ, ENABLED = (ACCOUNT + "/bindings-cache.wtf", SAVED + "/Bartender.lua",
                                    SAVED + "/Blizzard_EditMode.lua", ACCOUNT + "/Realm/Char/AddOns.txt")

    def pair(self):
        a, b = self.make_pc("A"), self.make_pc("B")
        for pc in (a, b):
            pc.write(self.BLIZZ, f"edit mode {pc.name}\n")
            pc.write(self.ENABLED, f"Bartender: enabled on {pc.name}\n")
            pc.write(self.BINDS, f"binds {pc.name}\n")
        return a, b

    def set(self, pc, name, value):
        self.run_cmd(pc, "set", option=name, value=value)

    def sync_both(self, a, b):
        self.run_cmd(a, "sync")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        cs.CHOICE_HANDLER = self.unexpected_question

    def names_in_newest_backup(self):
        with zipfile.ZipFile(self.snapshots()[-1]) as zf:
            return set(zf.namelist()) - {cs.MANIFEST}

    def test_files_are_sorted_into_the_right_choice(self):
        for arc, expected in (("WTF/Config.wtf", "include_config_wtf"),
                              ("WTF/Account/X/SavedVariables/Details.lua", "include_addon_settings"),
                              ("WTF/Account/X/Realm/Char/SavedVariables/Details.lua", "include_addon_settings"),
                              ("WTF/Account/X/Realm/Char/AddOns.txt", "include_addon_settings"),
                              ("WTF/Account/X/SavedVariables/Blizzard_EditMode.lua", "include_game_settings"),
                              ("WTF/Account/X/bindings-cache.wtf", "include_game_settings"),
                              ("WTF/Account/X/macros-cache.txt", "include_game_settings"),
                              ("WTF/Account/X/config-cache.wtf", "include_game_settings"),
                              ("WTF/Account/X/Realm/Char/layout-local.txt", "include_game_settings"),
                              ("AddOns/Details/Details.toc", "include_addons")):
            with self.subTest(arc=arc):
                self.assertEqual(cs.category(arc), expected)

    def test_addon_settings_only(self):
        a, b = self.pair()
        self.set(a, "game-settings", "off")
        self.sync_both(a, b)
        names = self.names_in_newest_backup()
        self.assertIn(self.ADDON, names)
        self.assertIn(self.ENABLED, names)
        self.assertNotIn(self.BINDS, names)
        self.assertNotIn(self.BLIZZ, names)
        self.assertNotIn(ACCOUNT + "/macros-cache.txt", names)
        self.assertEqual(b.read(self.ADDON), a.read(self.ADDON))
        self.assertEqual(b.read(self.BINDS), "binds B\n", "game settings were changed although switched off")
        self.assertEqual(b.read(self.BLIZZ), "edit mode B\n")
        self.assertIn('"B"', b.read("WTF/Config.wtf"))

    def test_game_settings_only(self):
        a, b = self.pair()
        self.set(a, "addon-settings", "off")
        self.sync_both(a, b)
        names = self.names_in_newest_backup()
        self.assertIn(self.BINDS, names)
        self.assertIn(self.BLIZZ, names)
        self.assertNotIn(self.ADDON, names)
        self.assertNotIn(self.ENABLED, names)
        self.assertEqual(b.read(self.BINDS), "binds A\n")
        self.assertIn('pc = "B"', b.read(self.ADDON), "addon settings were changed although switched off")
        self.assertEqual(b.read(self.ENABLED), "Bartender: enabled on B\n")

    def test_addon_installs_only(self):
        a, b = self.pair()
        self.set(a, "addon-files", "on")
        self.set(a, "addon-settings", "off")
        self.set(a, "game-settings", "off")
        b_settings = without_status(tree(b.wtf))
        self.sync_both(a, b)
        self.assertTrue(all(n.startswith("AddOns/") for n in self.names_in_newest_backup()))
        self.assertEqual(b.read("Interface/AddOns/Bartender/Bartender.lua"), "-- addon code A")
        self.assertEqual(without_status(tree(b.wtf)), b_settings, "settings were changed although switched off")

    def test_switching_a_choice_off_removes_nothing_from_any_pc(self):
        a, b = self.pair()
        self.sync_both(a, b)
        before_a, before_b = without_status(tree(a.wtf)), without_status(tree(b.wtf))
        self.set(a, "addon-settings", "off")
        for pc in (a, b, a, b):
            self.run_cmd(pc, "sync")
        self.assertEqual(without_status(tree(a.wtf)), before_a)
        self.assertEqual(without_status(tree(b.wtf)), before_b)
        b.write(self.ADDON, "only on B now\n")
        b.write(self.BINDS, "new binds from B\n")
        self.run_cmd(b, "sync")
        self.run_cmd(a, "sync")
        self.assertEqual(a.read(self.BINDS), "new binds from B\n")
        self.assertNotEqual(a.read(self.ADDON), "only on B now\n")
        self.set(a, "addon-settings", "on")
        self.run_cmd(b, "sync")
        self.run_cmd(a, "sync")
        self.assertEqual(a.read(self.ADDON), "only on B now\n")

    def test_backup_made_without_a_kind_never_deletes_that_kind(self):
        a, b = self.pair()
        self.set(a, "addon-settings", "off")
        self.run_cmd(a, "sync")                 # this backup holds no addon settings
        self.set(a, "addon-settings", "on")      # switched back on before B has synced
        b_addon_files = {k: v for k, v in without_status(tree(b.wtf)).items() if "SavedVariables" in k}
        self.run_cmd(b, "sync", prefer="cloud")
        after = {k: v for k, v in without_status(tree(b.wtf)).items() if "SavedVariables" in k}
        self.assertEqual({k: after.get(k) for k in b_addon_files if "Blizzard_" not in k},
                         {k: v for k, v in b_addon_files.items() if "Blizzard_" not in k},
                         "addon settings were deleted by a backup that never contained any")
        self.assertEqual(b.read(self.BINDS), "binds A\n")

    def test_at_least_one_choice_must_stay_on(self):
        a = self.make_pc("A")
        self.set(a, "game-settings", "off")
        with self.assertRaises(cs.SyncError):
            self.set(a, "addon-settings", "off")
        self.use(a)
        self.assertTrue(cs.open_session()["include_addon_settings"])
        with self.assertRaises(cs.SyncError):
            self.set(a, "everything", "on")

    def test_older_names_for_choices_still_work(self):
        a = self.make_pc("A")
        self.set(a, "addons", "on")
        self.use(a)
        self.assertTrue(cs.open_session()["include_addons"])


class CustomFolderTests(Base):
    def custom_pc(self, name):
        pc = self.make_pc(name, setup=False)
        elsewhere = self.tmp / f"elsewhere-{name}"
        shutil.move(str(pc.game / "WTF"), str(elsewhere / "Saved" / "WTF"))
        shutil.move(str(pc.game / "Interface" / "AddOns"), str(elsewhere / "Mods" / "AddOns"))
        self.use(pc)
        cs.save_setup(pc.game, "folder", self.cloud, None, name,
                      wtf=elsewhere / "Saved" / "WTF", addons=elsewhere / "Mods" / "AddOns")
        return pc, elsewhere

    def test_sync_uses_the_chosen_folders(self):
        a, a_else = self.custom_pc("A")
        b, b_else = self.custom_pc("B")
        self.run_cmd(a, "set", option="addon-files", value="on")
        self.assertTrue((a_else / "Mods" / "AddOns" / "SyncForever" / "SyncForever.toc").is_file())
        self.assertFalse((a.game / "Interface" / "AddOns").exists(), "the addon went to the standard folder")
        game_a, game_b = tree(a.game), tree(b.game)
        (a_else / "Saved" / "WTF" / "Account" / "MYACCOUNT" / "SavedVariables" / "Bartender.lua").write_text("custom A\n")
        self.run_cmd(a, "sync")
        self.answer("cloud")
        self.run_cmd(b, "sync")
        saved_b = b_else / "Saved" / "WTF" / "Account" / "MYACCOUNT" / "SavedVariables"
        self.assertEqual((saved_b / "Bartender.lua").read_text(), "custom A\n")
        self.assertTrue((saved_b / "SyncForever.lua").is_file(), "the status note belongs in the chosen folder")
        self.assertEqual((b_else / "Mods" / "AddOns" / "Bartender" / "Bartender.lua").read_text(), "-- addon code A")
        self.assertEqual(tree(a.game), game_a, "the game folder was touched although other folders were chosen")
        self.assertEqual(tree(b.game), game_b)

    def test_only_folders_named_wtf_and_addons_are_accepted(self):
        pc = self.make_pc("A", setup=False)
        documents = self.tmp / "Documents"
        documents.mkdir()
        (documents / "thesis.docx").write_text("important")
        self.use(pc)
        for kw in ({"wtf": documents}, {"addons": documents}, {"wtf": self.tmp / "missing" / "WTF"},
                   {"addons": self.tmp / "missing" / "AddOns"}):
            with self.subTest(**{k: str(v) for k, v in kw.items()}):
                with self.assertRaises(cs.SyncError):
                    cs.save_setup(pc.game, "folder", self.cloud, None, "A", addon=False, **kw)
                self.assertFalse((pc.home / "config.json").exists())
        self.assertEqual(tree(documents), {"thesis.docx": b"important"})

    def test_standard_folders_need_no_setting(self):
        pc = self.make_pc("A", setup=False)
        self.use(pc)
        cfg, _ = cs.save_setup(pc.game, "folder", self.cloud, None, "A", addon=False,
                               wtf=pc.game / "WTF", addons="")
        self.assertNotIn("wtf_dir", cfg)
        self.assertNotIn("addons_dir", cfg)
        self.assertEqual(cs.wtf_dir(cfg), pc.game / "WTF")
        self.assertEqual(cs.addons_dir(cfg), pc.game / "Interface" / "AddOns")


# ====================================================================== NAS / private cloud

class FakeNAS(BaseHTTPRequestHandler):
    files, folders, auth = {}, set(), "Basic " + base64.b64encode(b"wow:s3cret").decode()

    def log_message(self, *args):
        pass

    def reply(self, code, body=b""):
        self.send_response(code)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def allowed(self):
        if self.headers.get("Authorization") != self.auth:
            self.reply(401)
            return False
        return True

    def do_MKCOL(self):
        if self.allowed():
            path = self.path.rstrip("/")
            if path.rsplit("/", 1)[0] not in self.folders:
                return self.reply(409)
            if path in self.folders:
                return self.reply(405)
            self.folders.add(path)
            self.reply(201)

    def do_PROPFIND(self):
        if self.allowed():
            base = self.path.rstrip("/")
            if base not in self.folders:
                return self.reply(404)
            hrefs = [base + "/"] + [p for p in self.files if p.rsplit("/", 1)[0] == base]
            xml = ('<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">'
                   + "".join(f"<D:response><D:href>{h}</D:href></D:response>" for h in hrefs) + "</D:multistatus>")
            self.reply(207, xml.encode())

    def do_GET(self):
        if self.allowed():
            if self.path in self.files:
                return self.reply(200, self.files[self.path])
            self.reply(404)

    def do_PUT(self):
        if self.allowed():
            self.files[self.path] = self.rfile.read(int(self.headers.get("Content-Length", 0)))
            self.reply(201)

    def do_MOVE(self):
        if self.allowed():
            target = "/" + self.headers["Destination"].split("/", 3)[3]
            self.files[target] = self.files.pop(self.path)
            self.reply(201)

    def do_DELETE(self):
        if self.allowed():
            self.files.pop(self.path, None)
            self.reply(204)


class NasTests(Base):
    def setUp(self):
        super().setUp()
        FakeNAS.files, FakeNAS.folders = {}, {"", "/home", "/home/WoW"}
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), FakeNAS)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}/home/WoW"
        self.proxies = {k: os.environ.pop(k) for k in list(os.environ) if k.lower() in ("http_proxy", "https_proxy", "all_proxy")}

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        os.environ.update(self.proxies)
        super().tearDown()

    def nas_pc(self, name, install=True, password="s3cret", url=None):
        pc = self.make_pc(name, install=install, setup=False)
        self.use(pc)
        cs.save_setup(pc.game, "webdav", None, {"url": url or self.url, "user": "wow", "password": password}, name,
                      addon=False)
        return pc

    def remote_backups(self):
        return sorted(p for p in FakeNAS.files if p.endswith(".zip"))

    def test_sync_through_a_nas(self):
        a, b = self.nas_pc("A"), self.nas_pc("B", install=False)
        self.run_cmd(a, "sync")
        self.assertEqual(len(self.remote_backups()), 1)
        self.assertFalse([p for p in FakeNAS.files if p.endswith(".partial")])
        self.run_cmd(b, "sync")
        self.assertEqual(b.read(SAVED + "/Bartender.lua"), a.read(SAVED + "/Bartender.lua"))
        b.write(SAVED + "/Bartender.lua", "from B\n")
        self.run_cmd(b, "sync")
        self.run_cmd(a, "sync")
        self.assertEqual(a.read(SAVED + "/Bartender.lua"), "from B\n")

    def test_options_and_pruning_reach_the_nas(self):
        a, b = self.nas_pc("A"), self.nas_pc("B", install=False)
        self.run_cmd(a, "keep", count=2)
        for i in range(4):
            a.write(SAVED + "/Bartender.lua", f"edit {i}\n")
            self.run_cmd(a, "sync")
        self.assertEqual(len(self.remote_backups()), 2)
        self.use(b)
        self.assertEqual(cs.open_session()["keep"], 2)

    def test_wrong_password_or_folder_is_reported_at_setup(self):
        with self.assertRaises(cs.SyncError) as caught:
            self.nas_pc("A", password="wrong")
        self.assertIn("password", str(caught.exception))
        with self.assertRaises(cs.SyncError):
            self.nas_pc("C", url=self.url.replace("/home/WoW", "/nowhere/else"))

    def test_unreachable_nas_changes_nothing(self):
        a, b = self.nas_pc("A"), self.nas_pc("B")
        self.run_cmd(a, "sync")
        before = tree(b.game)
        self.server.shutdown()
        self.server.server_close()
        for command in ("sync", "backup", "restore"):
            with self.assertRaises(cs.SyncError):
                self.run_cmd(b, command)
            self.assertEqual(tree(b.game), before)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), FakeNAS)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def test_game_running_blocks_nas_sync_too(self):
        a = self.nas_pc("A")
        self.game_on()
        before = (dict(FakeNAS.files), tree(a.game))
        for command in ("sync", "backup", "restore"):
            with self.assertRaises(cs.SyncError):
                self.run_cmd(a, command)
        self.assertEqual((dict(FakeNAS.files), tree(a.game)), before)


if __name__ == "__main__":
    unittest.main(verbosity=2)
