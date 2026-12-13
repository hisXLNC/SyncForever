# SyncForever

[![Tests](https://github.com/hisXLNC/SyncForever/actions/workflows/tests.yml/badge.svg)](https://github.com/hisXLNC/SyncForever/actions/workflows/tests.yml)

Back up your World of Warcraft: Forever settings and addon settings, keep them in sync between PCs, and restore them on a new one. Your backups stay in your own cloud drive or on your own NAS.

![The SyncForever window](docs/window.png)

It has two parts:

- **The SyncForever app** (`SyncForever.exe`) does the syncing. It runs outside the game because addons can't touch the internet or your disk.
- **The in-game addon** (`SyncForever`) tells you at login when your settings were last backed up. Type `/syncforever` for details.

> **Status: beta.** The sync logic is covered by automated tests on Windows, macOS and Linux, but it is new and has had little use against the real game. Run the [self-test](#check-it-on-your-pc) first, and keep your own copy of your `WTF` folder until you trust it.

SyncForever is a fan project. It is not affiliated with or endorsed by Blizzard Entertainment. World of Warcraft is a trademark of Blizzard Entertainment, Inc.

## Download

Get `SyncForever.exe` from the [Releases page](https://github.com/hisXLNC/SyncForever/releases) and put it anywhere, for example on your Desktop. There is nothing to install and nothing else to download.

- Windows may show "Windows protected your PC" the first time, because the program is new and not signed. Choose **More info**, then **Run anyway**.
- Mac and Linux builds are on the same page. On a Mac, right-click the file and choose **Open** the first time.

## What you need

Somewhere to keep the backups: a cloud drive app (OneDrive, Google Drive, Dropbox, iCloud Drive) or your own NAS such as a Synology.

## Set up (do this once on each PC)

1. Double-click `SyncForever.exe`. The SyncForever window opens with its Settings page.
2. Press **Find my folders automatically**, or choose the game folder and where backups are stored yourself. Check what it found and give the PC a name.
3. Press **Save**, then **Sync now**.

The game folder is the one that contains `WTF` and `Interface`, for example `C:\Program Files (x86)\World of Warcraft\_forever_`.

Saving also copies the in-game addon into `Interface\AddOns`.

**Find my folders automatically** asks Windows and Battle.net where the game is installed, looks in the usual places on every drive, and looks for OneDrive, Google Drive, Dropbox, iCloud Drive and Synology Drive folders. It only fills in the boxes; nothing is saved until you press Save. If it finds more than one, the others are listed under each box.

The window is shown by Microsoft Edge or Chrome in a window of its own (Edge is part of Windows). It is a page that exists only on your PC; nothing in it is on the internet.

## Daily use

On Windows, SyncForever runs in the background: it starts with Windows and sits by the clock (its icon is a gold square with two arrows). Start the game however you like, from Battle.net or a shortcut, and SyncForever:

- backs up your settings as soon as the game closes;
- checks every 10 minutes, while the game is closed, for newer settings from your other PCs and brings them in;
- shows a short Windows notification when it has backed up or brought in settings, or if something needs a look.

Click the icon to open the window. Right-click it to sync now or quit. To switch this off, open **Settings** and turn off **Run in the background**.

You can also press **Sync & Play** instead of using your usual game shortcut. It will:

1. Pull down newer settings if another PC uploaded some.
2. Start the game, or wait for you to start it from Battle.net.
3. Back up your settings when you quit.

You can leave the window open or close it while you play. If you close it, SyncForever keeps running quietly until the game closes and the backup is made.

The window also shows whether anything is waiting to sync, lets you restore an older backup, has the switches for what to sync, and can open your backups folder or game folder.

![Choosing a backup to restore](docs/restore.png)

After picking a backup, SyncForever compares it with this PC and shows what a restore would change, for example which addons' settings differ. Then tick the parts to restore under **What to restore**, for example only addon settings. Below them, **Addons** lists every addon in the backup and marks the ones that differ from this PC; untick any you want to keep as they are, or search for one by name. Only what's ticked is restored. Everything else stays as it is on this PC, and the mix becomes your newest backup. From the command line: `restore --only addon-settings,sound` and `restore --addons DBM,ElvUI`.

**Advanced** holds the parts that are usually best left alone: **Which addons are on** and **Game caches**. They are unticked unless their switch is on. When you tick **Which addons are on**, the dialog lists each addon the restore would switch on or off, for example `AzerothGPS: on -> off`.

If any file on this PC was changed after the backup was made, the dialog lists those files, and the restore asks before replacing them. **List what would change** shows every file a restore would add, replace or remove in Activity, and changes nothing. From the command line: `restore --dry-run`.

### Updates

SyncForever checks for a new version when it starts and a few times a day. With the window open, a banner offers **Update now**. Running only by the clock, it updates itself while the game is closed. It downloads the new version from this project's GitHub releases, checks it against the release's checksums, and swaps it in. Your settings and backups are not touched.

To check straight away, press **Check for updates** at the bottom of the window, or right-click the icon by the clock and choose **Check for updates**. It tells you whether you have the newest version, whether a new one is ready to install, or whether one is still being prepared on GitHub.

On a new PC, do the setup, then press **Sync now**. If the PC already has settings of its own, you're asked which side to keep.

## Using your own NAS or private cloud

There are three ways to keep backups on a Synology or similar, all chosen in Settings:

| Way | Pick in Settings | Works away from home? |
|---|---|---|
| Synology Drive Client (or Nextcloud's desktop app) syncing a folder | "A folder", and choose the synced folder | Yes, the app syncs when it can reach the NAS |
| A shared folder on the NAS, such as `\\MyNAS\home\WoW` | "A folder", and choose the share | Only on your home network or VPN |
| WebDAV, with nothing else installed on the PC | "My own NAS or private cloud over WebDAV" | Yes, if the NAS is reachable from outside (your own domain, DDNS or a VPN) |

For WebDAV on a Synology:

1. Install the **WebDAV Server** package on the NAS and enable HTTPS in it.
2. Create a folder for the backups, for example `WoW` in your home folder.
3. In SyncForever's Settings, enter the address including that folder, such as `https://mynas.example.com:5006/home/WoW`, and your NAS user name and password.
4. If the NAS uses a self-signed certificate, press **Trust this NAS's certificate** and confirm the fingerprint. SyncForever then accepts only that exact certificate.

Things to know:

- The NAS password is stored on this PC in `config.json` in the `.syncforever` folder in your user folder, readable by your user account. Consider a separate NAS user that can only reach the backup folder.
- An `http://` address sends the password unencrypted. Only use one inside your home network.
- If the NAS can't be reached, syncing stops with a message and nothing is changed. You can still play; sync when you're back in reach.
- Port 5006 is Synology's usual WebDAV HTTPS port. Check yours in the WebDAV Server package if it doesn't connect.

## Commands

Everything in the window is also available from a terminal. On Windows, download `syncforever-cli.exe` from the Releases page for this (`SyncForever.exe` is the window and prints nothing in a terminal); on Mac and Linux the one program does both.

| Command | What it does |
|---|---|
| `play` | Sync, start the game, back up when you quit. |
| `sync` | Back up or restore, whichever is needed. |
| `backup` | Upload this PC's settings as a new backup. |
| `restore` | Replace this PC's settings with the newest backup. Add `--pick` to choose an older one, `--only addon-settings` for just some parts, `--addons DBM,ElvUI` for just some addons, `--dry-run` to only list what it would change. |
| `list` | Show the backups and how much space they use. |
| `status` | Show whether anything is waiting to be synced. |
| `options` | Show the sync options. |
| `set addon-settings off` | Choose what to sync (see below). |
| `set main this` | Make this PC the main PC, the one all your other PCs take their settings from (see below). `set main Desktop` picks another PC by name; `set main none` turns it off. |
| `set addons-only Bartender4,DBM` | Sync only these addons (see below). `set addons-only all` syncs every addon again. |
| `set backup-pace day` | Back up by itself at most once a day (or `week`, or `close` for every time the game closes). Changes wait on the PC until then; `sync` always backs up. |
| `set backup-every day` | Keep one backup per day from each PC (or `hour`, `week`, or `sync` for every sync). Syncing still happens right away. |
| `set keep-local 7` | Also keep the newest 7 of this PC's backups on this PC, apart from the cloud. `keep 3` sets the number kept in the cloud. |
| `set account 12345678#1` | On a PC several people play on, sync only your WoW account (see below). `set account everyone` goes back to the whole settings folder. |
| `undo` | Put back this PC's settings from before the last restore. |
| `watch` | The game is already running: back up when it closes. |
| `selftest` | Check that SyncForever works on this PC, without touching the game. |
| `setup` | Set up from the terminal. `setup --help` lists the choices. |

## Where backups go

Backups are zip files in a folder called `SyncForever\snapshots` inside the place you chose in Settings: a cloud drive folder such as `C:\Users\You\OneDrive`, a network share, or a folder on your NAS. Nothing is sent anywhere else.

The window names the place under its title, such as "Google Drive" or "your NAS"; hover over it for the exact folder.

## What is synced

You choose what follows you from PC to PC. In the window the choices are under "What to sync":

| Choice | On by default | Command | What it covers |
|---|---|---|---|
| Addon settings | Yes | `set addon-settings on` | Every addon's saved settings and profiles (the `SavedVariables` files). |
| Game settings | Yes | `set game-settings on` | The game's own saved settings, such as Edit Mode layouts (its `Blizzard_*` files). |
| Which addons are on | No | `set addon-list on` | Which addons are switched on for each character (`AddOns.txt`). Off, each PC keeps its own list. |
| Game caches | No | `set game-caches on` | The game's copies of what it also keeps on its server: keybinds, macros, chat and layout (`config-cache.wtf`, `bindings-cache.wtf`, `macros-cache.txt`, `chat-cache.txt`, `layout-local.txt`, `edit-mode-cache-*`, `flagged-cache-*`, `cache.md5`). The game rewrites these when you log in, so putting back old copies can leave them out of step. Best left off. |
| Graphics | No | `set graphics on` | Resolution, quality and display settings from `Config.wtf`. All PCs then share one set, so leave it off if their monitors differ. |
| Sound | No | `set sound on` | Volume levels and sound options from `Config.wtf`. |
| Addon installs | No | `set addon-files on` | The addons themselves (`Interface\AddOns`), so a new PC needs no addon installs. Backups get much larger. |

Before version 0.9.9, the addon list and the game caches were always synced, with addon settings and game settings. Backups made then still hold them, but a restore leaves them alone unless you tick them under **Advanced**. `.bak` and `.old` files are never synced or restored: the game makes those itself.

### Only some addons

Under "What to sync", **Which addons** → **Choose...** lets you pick the addons to sync instead of all of them. It applies to every PC.

- A picked addon's settings are synced, and the addon itself too when "Installed addons" is on.
- An addon comes with its own modules: ElvUI includes ElvUI_Options, and DBM includes DBM-Core, DBM-Party and the rest.
- Other addons' settings stay as each PC has them, and are never removed by a restore.
- Which addons are enabled per character isn't synced while only some addons are picked, because that list covers every addon.
- If installed addons are synced, also pick any library addons yours need (such as Ace3 or !BugGrabber).

From a terminal: `set addons-only Bartender4,Details,DBM`, and `set addons-only all` to go back to every addon.

### How often, and how many backups are kept

Under "What to sync", **How often a backup is kept** (`set backup-every day`) chooses between **Every sync** (the default), **One per hour**, **One per day** and **One per week**. It applies to every PC.

- Syncing always happens right away, whichever you choose: your other PCs still get your settings at their next sync.
- With one per day, a later backup from the same PC on the same day replaces that day's earlier one. So the backups kept stretch back over days, not just over your last few syncs. Each PC keeps its own backup of the day.
- It applies in the cloud, to the copies kept on this PC and in the second place. Choosing it tidies the cloud and this PC's copies straight away.

**How often to back up** (`set backup-pace day`) chooses when SyncForever backs up by itself after the game closes: **When the game closes** (the default), **Once a day** or **Once a week**. It applies to every PC.

- In between, your changes stay on the PC. Home says when they're next backed up, and your other PCs get them then.
- **Sync now** always backs up straight away.
- If another PC backed up in the meantime, nothing is replaced while your changes wait. You're asked which to keep when this PC's next backup is due, or when you press Sync now.

Keybindings (`bindings-cache.wtf`, under Game caches) are protected: an empty keybindings file is never backed up, and a restore never removes your keybindings.

Then you choose two numbers:

- **Backups kept in the cloud** (`set keep 3`): how many backups stay in your cloud folder or NAS. It's the same for every PC. The default is 7.
- **Copies kept on this PC** (`set keep-local 7`): each backup this PC makes is also copied to the PC itself, and this many are kept. Each PC chooses its own number. The default is 0, which keeps none. Setting a lower number removes the oldest copies straight away.

So you can keep only 3 backups in the cloud to save space there, and 7 on your PC. The copies on the PC are in `local-copies` in SyncForever's own folder (`%USERPROFILE%\.syncforever` on Windows). Under "Restore a backup", the ones no longer in the cloud are listed under "Kept on this PC only", and restoring one makes it the newest backup again for your other PCs.

The safety copies SyncForever makes before each restore, for Undo, are separate and not counted here.

- Use `off` in place of `on` to switch a choice off. At least one must stay on.
- Choices are stored with the backups, so changing one on any PC applies to all of them from their next sync.
- Switching a choice off deletes nothing. Files of that kind stay as they are on each PC and are no longer synced.
- The `.bak` copies the game keeps of every settings file are never synced.
- Graphics and sound share one file, `Config.wtf`, so SyncForever copies its lines one by one rather than the whole file. Your account name, realm list and hardware choices (which monitor, graphics card and speakers to use) always stay as each PC has them.

## A second place for backups

Each PC can also copy its backups to a second place, in case the first one is ever lost. For example, keep backups in Google Drive and also on your NAS. In **Settings**, under "Also back up to", choose **Another folder** (another cloud drive, a USB drive or a network share) or **A NAS or private cloud**, and how many backups to keep there.

- Your PCs still sync through the place under "Where to keep backups". The second place only receives copies.
- Each backup this PC makes is copied there straight away. If the second place is away (the NAS is off, the drive unplugged), the backup itself still works, and the copy is made at the next backup.
- "Backups kept there" counts only this PC's backups. Other PCs' backups in that place are never removed, so it's safe to point at a place another PC uses as its main one.
- The second place is laid out like the first, so if the first is ever lost, choose the second one under "Where to keep backups" and everything is there.
- It's each PC's own choice. Set it on every PC whose backups you want copied.

From a terminal: `setup --also-folder "G:\My Drive"` or `setup --also-webdav-url https://nas:5006/home/WoW --also-webdav-user wow`, with `--also-keep 3` for the number kept there and `--also-off` to stop.

## A main PC

Normally the newest change wins: whichever PC you last played on shares its settings with the others. If you'd rather keep one PC as the master copy, make it the **main PC**. Under "What to sync", choose it in **Main PC** (or run `set main this` on that PC). The choice applies to all your PCs.

- The main PC backs up whenever its settings change, and never takes settings from another PC.
- Your other PCs only ever take the main PC's newest backup. Each sync, and Sync & Play, brings it in as soon as the main PC has something new, without asking.
- Changes made on the other PCs stay on that PC and aren't uploaded. They are replaced the next time the main PC has new settings. The PC's settings from before are kept, so **Undo** can still put them back.
- "Restore a backup" works as usual on any PC. On the main PC, a restored backup becomes the newest one and reaches the others. On another PC it stays on that PC until the main PC has new settings.
- The main PC's newest backup is never removed to make room, however few backups you keep.
- To go back to the newest change winning, choose **None** (`set main none`).
- Every PC needs this version or newer for the main PC to work. Update them all.

## A PC several people play on

If others play WoW on the same PC, SyncForever can sync only your settings. In **Settings**, under "Whose settings to sync", choose **Only my WoW account** and pick your account from the list. The one marked "played last" is the account that logged in most recently, so if you're not sure which is yours, log in to the game, log out, and pick that one.

From then on, only your account's folder (`WTF\Account\<your account>`) is backed up and brought in. That holds your keybinds, macros, interface layout, chat settings and every addon's settings for your characters.

- Other people's accounts on the PC are never touched, and their playing never makes a backup.
- Graphics, sound and installed addons are shared by everyone on the PC, so they are left alone. Their switches under "What to sync" are greyed out on this PC.
- Auto sync works as usual: your settings are brought in before you play and backed up when you quit.
- The choice is per PC. Your own PCs can keep syncing everything while a shared one syncs only your account, all from the same backups.
- There is no separate login. Your cloud drive or NAS sign-in decides whose backups these are, and the account you pick decides which settings on the PC are yours.
- SyncForever's own settings belong to the Windows user. If everyone has their own Windows login, each person can set it up for their own account. If everyone shares one Windows login, SyncForever on it syncs one WoW account, so pick yours.

From a terminal: `set account 12345678#1`, or `setup --account 12345678#1` when setting up.

## Non-standard folders

SyncForever expects settings in `WTF` and addons in `Interface\AddOns`, both inside the game folder. If yours are somewhere else, for example moved to another drive, choose them in **Settings** under "Settings folder (WTF)" and "Addons folder (AddOns)". Leave those empty for the standard places.

![The Settings page](docs/settings.png)

The folders you choose must be named `WTF` and `AddOns`. A restore replaces what is inside them, so SyncForever refuses any other folder to make sure it can't be pointed at something like your Documents by mistake. The choice is per PC.

## Safety

SyncForever only ever writes inside the game's `WTF` settings folder, plus `Interface\AddOns` if you turn addon installs on, and the `SyncForever_PreRestore_...` copies of `WTF` it makes next to it before each restore. It never touches the game program, its data files, or anything else.

**While the game is running, nothing syncs.**

- Sync, backup, restore and undo all refuse to start while WoW is running, and there is no way to override that.
- In the window, **Sync now** and **Restore a backup...** are switched off while the game runs. The main button becomes **Back up when I quit**, which waits for the game to close.
- If SyncForever can't tell whether the game is running, it treats that as running and does nothing.
- It checks again right before it changes any file, and after making a backup. A backup made while the game started up is thrown away.
- After the game closes, it waits a few seconds for the game to finish saving before it reads anything.

**Restores go to the right place.**

- Settings are restored into this PC's own `WTF` folder (or the one chosen in Settings), and addons into its `AddOns` folder. The restore dialog shows the folder when you hover over its first line, and every restore reports where it put things.
- If the game folder or a chosen folder is missing, for example after moving the game or unplugging a drive, SyncForever stops and changes nothing. It never rebuilds a settings folder somewhere else.
- A folder that doesn't look like a WoW game folder is refused in Settings.
- Each restored file is read back and compared with the backup. If anything didn't arrive intact, it says so and points you to Undo.
- A backup made from a different version of the game (say `_retail_` when this PC uses `_forever_`) is questioned before it is restored.

**Restores can be undone.**

- Before every restore, the whole `WTF` folder is copied as it is, every file in it, to a folder next to it named by the time, such as `_forever_\SyncForever_PreRestore_2026-12-11_0032`. The newest 5 copies are kept. To go back by hand, close the game and copy the files from one of them into `WTF`.
- Before a restore replaces anything, this PC's current synced settings are also saved to `.syncforever\local-backups` in your user folder (newest 5 kept). Those are what Undo uses.
- If files on this PC were changed after the backup you're restoring was made, SyncForever lists them and asks before replacing them.
- The in-game addon shows the last restore: when it happened and which PC's backup, from what time, was put back. Type `/syncf` to see it.
- **Restore a backup...** lists those under "Undo", or run `undo`.
- A backup is checked before use. A damaged, half-downloaded or tampered file is refused and nothing is changed.
- Files you have marked read-only are left alone.
- If both this PC and your backups changed since the last sync, it asks which to keep. It never overwrites unsynced changes without asking.

Don't play on two PCs at the same time; the PC that quits last would win.

## Check it on your PC

Before the first real sync, press **Test this PC** at the bottom of the window (or run `syncforever-cli selftest`).

It runs 124 checks in a temporary folder with pretend game folders, and never touches your real game or backups. One check starts a harmless Windows program renamed to `Wow.exe` to confirm SyncForever really detects a running game on your PC. If it says it failed, don't sync until that is sorted out.

## If the addon shows as out of date

The addon's `.toc` file declares interface version `16001`. If the game lists it as out of date, type this in game chat to see the right number:

```
/dump (select(4, GetBuildInfo()))
```

Then put that number on the first line of `Interface\AddOns\SyncForever\SyncForever.toc`, and please report it on GitHub so it can be fixed for everyone. Syncing works either way; the addon only shows status.

## For developers

The app is written in Go with no dependencies outside the standard library, and builds into a single program for Windows, macOS and Linux.

```
go test ./...
go build .
```

The tests work in a temporary folder and need no game install. The same tests run on Windows, macOS and Linux for every change (see the badge at the top), and are built into the program as its self-test.

- `internal/core` holds all the sync logic.
- `internal/checks` is the test suite.
- `internal/ui` is the window: a page served only to this PC.
- `main.go` is the command line.
- `addon/SyncForever` is the in-game addon. It is the only part that can be listed on addon sites.

For the Windows program without a console window, build with `go build -ldflags "-H windowsgui" -o SyncForever.exe .`

Bug reports and pull requests are welcome on [GitHub](https://github.com/hisXLNC/SyncForever/issues).

## Licence

MIT. See [LICENSE](LICENSE).
