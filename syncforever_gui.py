#!/usr/bin/env python3
"""The window for SyncForever. All the real work is done by syncforever.py."""
import argparse
import os
import queue
import socket
import sys
import threading
import traceback
import tkinter as tk
from tkinter import filedialog, messagebox

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import syncforever as cs  # noqa: E402

BG, CARD, FIELD = "#12141a", "#1c2029", "#262b37"
TEXT, MUTED, LINE = "#ecebe8", "#98a0ad", "#2e3442"
GOLD, GOLD_HOVER, GREEN, RED, BLUE = "#f0b232", "#ffc84f", "#4cc38a", "#ef6a62", "#58a6ff"
FONT = "Segoe UI" if cs.IS_WINDOWS else "Helvetica Neue" if cs.IS_MAC else "DejaVu Sans"
MONO = "Consolas" if cs.IS_WINDOWS else "Menlo" if cs.IS_MAC else "DejaVu Sans Mono"


def font(size=10, weight="normal"):
    return (FONT, size, weight)


class Button(tk.Label):
    """A flat button that looks the same on every platform."""

    def __init__(self, parent, text, command, primary=False, **kw):
        self.colors = (GOLD, GOLD_HOVER, "#1a1408") if primary else (FIELD, "#323949", TEXT)
        super().__init__(parent, text=text, bg=self.colors[0], fg=self.colors[2], cursor="hand2",
                         font=font(12 if primary else 10, "bold" if primary else "normal"),
                         padx=22 if primary else 14, pady=11 if primary else 8, **kw)
        self.command, self.enabled = command, True
        self.bind("<Enter>", lambda e: self.enabled and self.config(bg=self.colors[1]))
        self.bind("<Leave>", lambda e: self.enabled and self.config(bg=self.colors[0]))
        self.bind("<Button-1>", lambda e: self.enabled and self.command())

    def set_enabled(self, enabled):
        self.enabled = enabled
        self.config(bg=self.colors[0] if enabled else FIELD, fg=self.colors[2] if enabled else "#5d6573",
                    cursor="hand2" if enabled else "arrow")


def card(parent, title=None):
    outer = tk.Frame(parent, bg=CARD, highlightbackground=LINE, highlightthickness=1)
    inner = tk.Frame(outer, bg=CARD)
    inner.pack(fill="both", expand=True, padx=18, pady=14)
    if title:
        tk.Label(inner, text=title.upper(), bg=CARD, fg=MUTED, font=font(8, "bold")).pack(anchor="w", pady=(0, 8))
    return outer, inner


def entry(parent, variable, show=None, width=44):
    return tk.Entry(parent, textvariable=variable, show=show, width=width, bg=FIELD, fg=TEXT, relief="flat",
                    insertbackground=TEXT, highlightthickness=1, highlightbackground=LINE,
                    highlightcolor=GOLD, font=font(10))


def check(parent, text, variable, command=None):
    return tk.Checkbutton(parent, text=text, variable=variable, command=command, bg=CARD, fg=TEXT,
                          activebackground=CARD, activeforeground=TEXT, selectcolor=FIELD,
                          highlightthickness=0, bd=0, font=font(10), anchor="w", cursor="hand2")


class QueueWriter:
    def __init__(self, q):
        self.q = q

    def write(self, text):
        if text:
            self.q.put(("log", text))

    def flush(self):
        pass


class App:
    def __init__(self, root):
        self.root = root
        self.q = queue.Queue()
        self.busy = False
        self.playing = False
        self.loading_options = False
        self.game_on = False          # True also when it can't be determined
        self.configured = False
        root.title("SyncForever")
        root.configure(bg=BG)
        root.geometry("760x740")
        root.minsize(680, 620)

        sys.stdout = sys.stderr = QueueWriter(self.q)
        cs.CHOICE_HANDLER = self.choose_from_worker

        self.build()
        root.after(80, self.pump)
        threading.Thread(target=self.watch_game, daemon=True).start()
        root.protocol("WM_DELETE_WINDOW", self.on_close)
        if cs.load_json(cs.CONFIG_FILE, None):
            self.refresh()
        else:
            self.set_headline("Welcome! Let's set up this PC.", MUTED, "Choose your game folder and where backups go.")
            root.after(300, self.open_settings)

    # ------------------------------------------------------------ layout

    def build(self):
        page = tk.Frame(self.root, bg=BG)
        page.pack(fill="both", expand=True, padx=22, pady=18)

        head = tk.Frame(page, bg=BG)
        head.pack(fill="x")
        titles = tk.Frame(head, bg=BG)
        titles.pack(side="left")
        tk.Label(titles, text="SyncForever", bg=BG, fg=TEXT, font=font(18, "bold")).pack(anchor="w")
        self.subtitle = tk.Label(titles, text="", bg=BG, fg=MUTED, font=font(9), wraplength=560, justify="left")
        self.subtitle.pack(anchor="w", pady=(2, 0))
        self.settings_btn = Button(head, "Settings", self.open_settings)
        self.settings_btn.pack(side="right", anchor="n")

        outer, box = card(page)
        outer.pack(fill="x", pady=(16, 0))
        row = tk.Frame(box, bg=CARD)
        row.pack(fill="x")
        self.dot = tk.Canvas(row, width=16, height=16, bg=CARD, highlightthickness=0)
        self.dot.pack(side="left", padx=(0, 10))
        self.dot_item = self.dot.create_oval(2, 2, 14, 14, fill=MUTED, outline="")
        self.headline = tk.Label(row, text="", bg=CARD, fg=TEXT, font=font(14, "bold"), anchor="w")
        self.headline.pack(side="left", fill="x")
        self.detail = tk.Label(box, text="", bg=CARD, fg=MUTED, font=font(10), anchor="w", justify="left",
                               wraplength=640)
        self.detail.pack(fill="x", pady=(6, 0))

        facts = tk.Frame(box, bg=CARD)
        facts.pack(fill="x", pady=(14, 0))
        self.facts = {}
        for i, (key, label) in enumerate((("last", "Last backup"), ("size", "Your settings"), ("kept", "Backups kept"))):
            cell = tk.Frame(facts, bg=CARD)
            cell.grid(row=0, column=i, sticky="w", padx=(0, 26))
            tk.Label(cell, text=label.upper(), bg=CARD, fg=MUTED, font=font(8, "bold")).pack(anchor="w")
            self.facts[key] = tk.Label(cell, text="-", bg=CARD, fg=TEXT, font=font(11))
            self.facts[key].pack(anchor="w", pady=(2, 0))

        actions = tk.Frame(page, bg=BG)
        actions.pack(fill="x", pady=(16, 0))
        self.play_btn = Button(actions, "Sync & Play", self.play, primary=True)
        self.play_btn.pack(side="left")
        self.sync_btn = Button(actions, "Sync now",
                               lambda: self.game_on or self.run_command("Syncing", "sync"))
        self.sync_btn.pack(side="left", padx=(10, 0))
        self.restore_btn = Button(actions, "Restore a backup...", self.restore)
        self.restore_btn.pack(side="left", padx=(10, 0))
        self.refresh_btn = Button(actions, "Refresh", self.refresh)
        self.refresh_btn.pack(side="right")

        outer, box = card(page, "What to sync")
        outer.pack(fill="x", pady=(16, 0))
        tk.Label(box, text="Tick what should follow you from PC to PC. This applies to all your PCs.",
                 bg=CARD, fg=MUTED, font=font(9)).pack(anchor="w", pady=(0, 6))
        self.keep_var = tk.StringVar(value="7")
        self.option_vars, self.option_checks = {}, []
        grid = tk.Frame(box, bg=CARD)
        grid.pack(fill="x")
        grid.columnconfigure(0, weight=1, uniform="options")
        grid.columnconfigure(1, weight=1, uniform="options")
        choices = (("addon-settings", "Addon settings", "Every addon's saved settings and profiles."),
                   ("game-settings", "Game settings", "Keybinds, macros, interface options, chat."),
                   ("graphics", "Graphics, sound and display", "Leave off if your PCs' hardware differs."),
                   ("addon-files", "Addon installs", "The addons themselves. Much larger backups."))
        for i, (name, title, note) in enumerate(choices):
            var = tk.BooleanVar()
            cell = tk.Frame(grid, bg=CARD)
            cell.grid(row=i // 2, column=i % 2, sticky="w", pady=(0, 8))
            box_ = check(cell, title, var, lambda name=name, var=var: self.set_option(name, var))
            box_.pack(anchor="w")
            tk.Label(cell, text=note, bg=CARD, fg=MUTED, font=font(9)).pack(anchor="w", padx=(24, 0))
            self.option_vars[cs.OPTION_NAMES[name]] = var
            self.option_checks.append(box_)
        keep_row = tk.Frame(box, bg=CARD)
        keep_row.pack(anchor="w", pady=(4, 0))
        tk.Label(keep_row, text="Keep the newest", bg=CARD, fg=TEXT, font=font(10)).pack(side="left")
        self.keep_spin = tk.Spinbox(keep_row, from_=1, to=99, width=4, textvariable=self.keep_var, bg=FIELD, fg=TEXT,
                                    buttonbackground=FIELD, relief="flat", insertbackground=TEXT, font=font(10),
                                    highlightthickness=1, highlightbackground=LINE, justify="center",
                                    disabledbackground=FIELD, disabledforeground=MUTED,
                                    command=self.set_keep)
        self.keep_spin.pack(side="left", padx=8)
        self.keep_spin.bind("<Return>", lambda e: self.set_keep())
        self.keep_spin.bind("<FocusOut>", lambda e: self.set_keep())
        tk.Label(keep_row, text="backups", bg=CARD, fg=TEXT, font=font(10)).pack(side="left")
        self.applied_keep = None

        outer, box = card(page, "Activity")
        outer.pack(fill="both", expand=True, pady=(16, 0))
        self.log = tk.Text(box, height=7, bg=CARD, fg=MUTED, relief="flat", wrap="word", font=(MONO, 9),
                           highlightthickness=0, state="disabled", padx=0, pady=0)
        self.log.pack(fill="both", expand=True)
        self.log.tag_config("error", foreground=RED)
        self.log.tag_config("step", foreground=TEXT)

    # ------------------------------------------------------------ helpers

    def set_headline(self, text, color, detail=""):
        self.headline.config(text=text)
        self.dot.itemconfig(self.dot_item, fill=color)
        self.detail.config(text=detail)

    def write_log(self, text, tag=None):
        self.log.config(state="normal")
        self.log.insert("end", text, tag)
        self.log.see("end")
        self.log.config(state="disabled")

    def watch_game(self):
        """Background check, every few seconds, so the buttons can't start a sync while WoW runs."""
        while True:
            cfg = cs.load_json(cs.CONFIG_FILE, None)
            running = bool(cfg) and cs.game_running(cs.Path(cfg["wow_dir"]))
            self.q.put(("game", running, bool(cfg)))
            threading.Event().wait(4)

    def set_game(self, running, configured):
        changed = running != self.game_on
        self.game_on, self.configured = running, configured
        self.update_buttons()
        if changed and not self.busy and configured:
            if running:
                self.set_headline("WoW is running", BLUE, "Syncing is switched off until you quit. Press "
                                  "'Back up when I quit' and leave this window open.")
            else:
                self.refresh()

    def update_buttons(self):
        busy, blocked = self.busy, self.game_on
        self.sync_btn.set_enabled(not busy and not blocked)
        self.restore_btn.set_enabled(not busy and not blocked)
        for btn in (self.refresh_btn, self.settings_btn):
            btn.set_enabled(not busy)
        self.play_btn.set_enabled(not busy or self.playing)
        self.play_btn.config(text="Stop waiting" if self.playing
                             else "Back up when I quit" if blocked else "Sync & Play")

    def set_busy(self, busy, label=""):
        self.busy = busy
        self.update_buttons()
        state = "disabled" if busy else "normal"
        for widget in (*self.option_checks, self.keep_spin):
            widget.config(state=state)
        if busy and label:
            self.write_log(f"[{cs.datetime.now().strftime('%Y-%m-%d %H:%M:%S')}] {label}...\n", "step")

    def start(self, label, work, then_refresh=True):
        if self.busy:
            return
        self.set_busy(True, label)

        def runner():
            error = None
            try:
                work()
            except cs.SyncError as err:
                error = str(err)
            except Exception as err:  # keep the window alive whatever happens
                error = f"Unexpected problem: {err!r}"
            self.q.put(("done", error, then_refresh))

        threading.Thread(target=runner, daemon=True).start()

    def pump(self):
        try:
            while True:
                item = self.q.get_nowait()
                kind = item[0]
                if kind == "log":
                    self.write_log(item[1])
                elif kind == "status":
                    self.show_status(item[1], item[2])
                elif kind == "game":
                    self.set_game(item[1], item[2])
                elif kind == "choice":
                    self.show_choice(*item[1:])
                elif kind == "done":
                    self.playing = False
                    self.set_busy(False)
                    if item[1]:
                        self.write_log(item[1].strip() + "\n", "error")
                    if item[2]:
                        self.refresh()
        except queue.Empty:
            pass
        self.root.after(80, self.pump)

    # ------------------------------------------------------------ status

    def refresh(self):
        def work():
            cfg = cs.open_session()
            self.q.put(("status", cfg, cs.get_status(cfg)))
        self.start("", work, then_refresh=False)

    def show_status(self, cfg, st):
        self.subtitle.config(text=f"{cfg['pc_name']}   |   settings in {cs.wtf_dir(cfg)}\n"
                                  f"backups in {cs.storage_label(cfg)}")
        if st["game_running"]:
            self.set_headline("WoW is running", BLUE, "Syncing is switched off until you quit. Press "
                              "'Back up when I quit' and leave this window open.")
        elif st["local_changed"] and st["cloud_changed"]:
            self.set_headline("Both this PC and your backups have changed", RED,
                              f"The newest backup is from {st['latest_pc']}. Sync will ask which to keep.")
        elif st["cloud_changed"]:
            self.set_headline(f"Newer settings from {st['latest_pc']} are ready", BLUE,
                              "Sync to bring them onto this PC. Your current settings are saved first.")
        elif st["local_changed"]:
            self.set_headline("This PC has changes that aren't backed up", GOLD, "Sync to back them up.")
        elif not st["files"] and not st["backups"]:
            self.set_headline("Nothing to back up yet", MUTED, "Start the game once on this PC, then sync.")
        else:
            self.set_headline("Everything is in sync", GREEN, "Start the game with Sync & Play to keep it that way.")
        if st["latest_time"]:
            self.facts["last"].config(text=f"{cs.when_text(st['latest_time'])}  ({cs.human_age(st['latest_time'])}, "
                                           f"{st['latest_pc']})")
        else:
            self.facts["last"].config(text="none yet")
        self.facts["size"].config(text=f"{st['files']} files, {cs.human_size(st['bytes'])}")
        self.facts["kept"].config(text=f"{st['backups']} of {cfg['keep']}")
        self.loading_options = True
        for key, var in self.option_vars.items():
            var.set(cfg[key])
        self.keep_var.set(str(cfg["keep"]))
        self.applied_keep = cfg["keep"]
        self.loading_options = False

    # ------------------------------------------------------------ actions

    @staticmethod
    def args(**kw):
        base = dict(prefer=None, no_launch=False, pick=False)
        base.update(kw)
        return argparse.Namespace(**base)

    def run_command(self, label, command, **kw):
        self.start(label, lambda: cs.run(command, self.args(**kw)))

    def play(self):
        if self.playing:
            cs.CANCEL.set()
            return
        if self.busy:
            return
        self.playing = True
        if self.game_on:
            self.run_command("Waiting for you to quit the game", "watch")
        else:
            self.run_command("Syncing, then starting the game", "play")

    def restore(self):
        if not self.game_on:
            self.run_command("Looking up your backups", "restore", pick=True)

    def set_option(self, name, variable):
        if self.loading_options:
            return
        value = "on" if variable.get() else "off"
        self.run_command(f"Turning {name.replace('-', ' ')} sync {value}", "set", option=name, value=value)

    def set_keep(self):
        text = self.keep_var.get().strip()
        if self.loading_options or self.busy or not text.isdigit() or int(text) < 1:
            return
        if int(text) != self.applied_keep:
            self.applied_keep = int(text)
            self.run_command(f"Keeping the newest {text} backups", "keep", count=int(text))

    def on_close(self):
        if self.playing and not messagebox.askyesno(
                "Close SyncForever?", "SyncForever is waiting to back up your settings when you quit the game.\n\n"
                "Close it anyway? Your changes will be backed up at the next sync instead.", parent=self.root):
            return
        self.root.destroy()

    # ------------------------------------------------------------ questions

    def choose_from_worker(self, prompt, options):
        """Called on the worker thread; shows a dialog on the window's thread and waits."""
        holder, answered = {}, threading.Event()
        self.q.put(("choice", prompt, options, holder, answered))
        answered.wait()
        if "value" not in holder:
            raise cs.SyncError("Cancelled.")
        return holder["value"]

    def dialog(self, title):
        win = tk.Toplevel(self.root, bg=BG)
        win.title(title)
        win.transient(self.root)
        win.resizable(False, False)
        body = tk.Frame(win, bg=BG)
        body.pack(padx=22, pady=18, fill="both", expand=True)
        return win, body

    def show_choice(self, prompt, options, holder, answered):
        win, body = self.dialog("SyncForever")
        tk.Label(body, text=prompt, bg=BG, fg=TEXT, font=font(11, "bold"), wraplength=520, justify="left").pack(anchor="w")
        picked = tk.IntVar(value=0)
        for i, (_, label) in enumerate(options):
            tk.Radiobutton(body, text=label, variable=picked, value=i, bg=BG, fg=TEXT, selectcolor=FIELD,
                           activebackground=BG, activeforeground=TEXT, highlightthickness=0, font=font(10),
                           anchor="w", justify="left", wraplength=500, cursor="hand2").pack(anchor="w", pady=(8, 0))

        def finish(ok):
            if ok:
                holder["value"] = options[picked.get()][0]
            win.destroy()
            answered.set()

        buttons = tk.Frame(body, bg=BG)
        buttons.pack(anchor="e", pady=(18, 0))
        Button(buttons, "Cancel", lambda: finish(False)).pack(side="left", padx=(0, 10))
        Button(buttons, "Continue", lambda: finish(True), primary=True).pack(side="left")
        win.protocol("WM_DELETE_WINDOW", lambda: finish(False))
        self.center(win)
        win.grab_set()

    def center(self, win):
        win.update_idletasks()
        x = self.root.winfo_rootx() + (self.root.winfo_width() - win.winfo_width()) // 2
        y = self.root.winfo_rooty() + (self.root.winfo_height() - win.winfo_height()) // 3
        win.geometry(f"+{max(x, 0)}+{max(y, 0)}")

    # ------------------------------------------------------------ settings

    def open_settings(self):
        if self.busy:
            return
        old = cs.load_json(cs.CONFIG_FILE, {})
        dav = old.get("webdav") or {}
        games, clouds = cs.detect_wow_dirs(), cs.detect_cloud_dirs()
        folder_default = old.get("cloud_dir", "") if old.get("storage", "folder") == "folder" else ""
        v = {
            "wow": tk.StringVar(value=old.get("wow_dir") or (str(games[0]) if games else "")),
            "name": tk.StringVar(value=old.get("pc_name") or cs.safe_name(socket.gethostname())),
            "storage": tk.StringVar(value=old.get("storage", "folder")),
            "cloud": tk.StringVar(value=folder_default or (str(clouds[0]) if clouds else "")),
            "url": tk.StringVar(value=dav.get("url", "")),
            "user": tk.StringVar(value=dav.get("user", "")),
            "password": tk.StringVar(value=dav.get("password", "")),
            "wtf": tk.StringVar(value=old.get("wtf_dir", "")),
            "addons": tk.StringVar(value=old.get("addons_dir", "")),
        }
        pinned = {"pem": dav.get("pinned_cert", "")}
        win, body = self.dialog("Settings")

        def label(text, muted=False, pady=(12, 4)):
            tk.Label(body, text=text, bg=BG, fg=MUTED if muted else TEXT, font=font(9 if muted else 10),
                     wraplength=540, justify="left").pack(anchor="w", pady=pady)

        def browse_row(variable, title):
            row = tk.Frame(body, bg=BG)
            row.pack(fill="x")
            entry(row, variable, width=58).pack(side="left", ipady=5)

            def pick():
                chosen = filedialog.askdirectory(parent=win, title=title, initialdir=variable.get() or None)
                if chosen:
                    variable.set(os.path.normpath(chosen))
            Button(row, "Browse...", pick).pack(side="left", padx=(8, 0))

        label("Game folder", pady=(0, 4))
        browse_row(v["wow"], "Choose the WoW Forever game folder")
        label("The folder that contains WTF and Interface, for example "
              "...\\World of Warcraft\\_forever_", muted=True, pady=(4, 0))
        label("Settings folder (WTF), only if it is somewhere unusual")
        browse_row(v["wtf"], "Choose the WTF settings folder")
        label("Addons folder (AddOns), only if it is somewhere unusual")
        browse_row(v["addons"], "Choose the AddOns folder")
        label("Leave these empty to use WTF and Interface\\AddOns inside the game folder.", muted=True, pady=(4, 0))
        label("Name of this PC")
        entry(body, v["name"], width=30).pack(anchor="w", ipady=5)

        label("Where backups are stored", pady=(18, 4))
        radio = dict(bg=BG, fg=TEXT, selectcolor=FIELD, activebackground=BG, activeforeground=TEXT,
                     highlightthickness=0, font=font(10), cursor="hand2", variable=v["storage"])
        tk.Radiobutton(body, text="A folder: cloud drive (OneDrive, Google Drive, Dropbox, Synology Drive) "
                       "or network share", value="folder", **radio).pack(anchor="w")
        folder_box = tk.Frame(body, bg=BG)
        tk.Radiobutton(body, text="My own NAS or private cloud over WebDAV (Synology, Nextcloud...)",
                       value="webdav", **radio).pack(anchor="w", pady=(4, 0))
        nas_box = tk.Frame(body, bg=BG)

        row = tk.Frame(folder_box, bg=BG)
        row.pack(fill="x", pady=(6, 0))
        entry(row, v["cloud"], width=58).pack(side="left", ipady=5)

        def pick_cloud():
            chosen = filedialog.askdirectory(parent=win, title="Choose the folder for backups",
                                             initialdir=v["cloud"].get() or None)
            if chosen:
                v["cloud"].set(os.path.normpath(chosen))
        Button(row, "Browse...", pick_cloud).pack(side="left", padx=(8, 0))

        grid = tk.Frame(nas_box, bg=BG)
        grid.pack(anchor="w", pady=(6, 0))
        for i, (text, key, show) in enumerate((("Address", "url", None), ("User name", "user", None),
                                               ("Password", "password", "*"))):
            tk.Label(grid, text=text, bg=BG, fg=MUTED, font=font(9)).grid(row=i, column=0, sticky="w", padx=(0, 12), pady=3)
            entry(grid, v[key], show=show, width=52).grid(row=i, column=1, sticky="w", ipady=5, pady=3)
        tk.Label(nas_box, text="Address example: https://mynas.example.com:5006/home/WoW  (the folder must exist)",
                 bg=BG, fg=MUTED, font=font(9)).pack(anchor="w", pady=(4, 0))
        trust_row = tk.Frame(nas_box, bg=BG)
        trust_row.pack(anchor="w", pady=(8, 0))
        trust_note = tk.Label(trust_row, bg=BG, fg=MUTED, font=font(9),
                              text="Certificate trusted" if pinned["pem"] else "Only needed for a self-signed certificate")

        def trust():
            try:
                pem, fingerprint = cs.fetch_certificate(v["url"].get().strip())
            except cs.SyncError as err:
                messagebox.showerror("Certificate", str(err), parent=win)
                return
            if messagebox.askyesno("Trust this certificate?", "Your NAS presented a certificate with this SHA-256 "
                                   f"fingerprint:\n\n{fingerprint}\n\nOnly trust it if you are on your home network or "
                                   "it matches what your NAS shows. Trust it?", parent=win):
                pinned["pem"] = pem
                trust_note.config(text="Certificate trusted", fg=GREEN)
        Button(trust_row, "Trust this NAS's certificate", trust).pack(side="left")
        trust_note.pack(side="left", padx=(10, 0))

        problem = tk.Label(body, text="", bg=BG, fg=RED, font=font(9), wraplength=540, justify="left")
        buttons = tk.Frame(body, bg=BG)

        def show_storage(*_):
            folder_box.pack_forget()
            nas_box.pack_forget()
            target = nas_box if v["storage"].get() == "webdav" else folder_box
            target.pack(fill="x", padx=(24, 0), before=problem)
        problem.pack(anchor="w", pady=(12, 0))
        buttons.pack(anchor="e", pady=(6, 0))
        v["storage"].trace_add("write", show_storage)
        show_storage()

        def save():
            values = {k: var.get().strip() for k, var in v.items()}
            values["password"] = v["password"].get()
            webdav = {"url": values["url"], "user": values["user"], "password": values["password"],
                      "pinned_cert": pinned["pem"]}
            if values["storage"] == "webdav" and values["url"].lower().startswith("http://") and not messagebox.askyesno(
                    "Unencrypted connection", "This address uses http://, so your NAS password and settings travel "
                    "unencrypted. That is only reasonable inside your home network.\n\nContinue?", parent=win):
                return
            win.destroy()
            self.start("Saving settings and checking the connection", lambda: self.save_settings(values, webdav))

        Button(buttons, "Cancel", win.destroy).pack(side="left", padx=(0, 10))
        Button(buttons, "Save", save, primary=True).pack(side="left")
        self.center(win)
        win.grab_set()

    def save_settings(self, values, webdav):
        cfg, first_pc = cs.save_setup(values["wow"], values["storage"], values["cloud"], webdav, values["name"],
                                      wtf=values["wtf"], addons=values["addons"])
        print(f"Saved. Backups are stored in {cs.storage_label(cfg)}")
        if first_pc:
            print("This is the first PC here. Press Sync now to make the first backup.")
        elif cs.snapshot_count(cfg):
            print(f"Found {cs.snapshot_count(cfg)} existing backup(s). Press Sync now to bring them onto this PC.")


def main():
    try:
        root = tk.Tk()
        App(root)
        root.mainloop()
    except Exception:
        cs.APP_DIR.mkdir(parents=True, exist_ok=True)
        (cs.APP_DIR / "gui-error.log").write_text(traceback.format_exc(), encoding="utf-8")
        raise


if __name__ == "__main__":
    main()
