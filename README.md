# LeakPok Agent

Windows agent that automatically uploads your poker hand histories to
[LeakPok](https://leakpok.com). Go + Fyne, standalone binary: no runtime to install.

The code is public so that anyone can check what the agent reads on their computer and what it
sends.

Publisher shown by Windows: **SecureMyData**, the holder of LeakPok's code signing certificate.

## Installation

Download `leakpok-agent.exe` and open it. On first launch the agent offers to install itself:

- it copies itself to `%LOCALAPPDATA%\Programs\LeakPok\leakpok-agent.exe`, for the current user
  only, with no administrator rights;
- it adds a Start menu shortcut and, if you leave the box ticked, a desktop shortcut;
- it starts with Windows, in the notification area;
- it appears in Windows **Installed apps**, where **Uninstall** removes the shortcuts, the startup
  entry, the program folder and the local settings (`%APPDATA%\LeakPok`, which holds the token).
  Hands already sent stay in your LeakPok account.

« Run without installing » keeps it where it is. Agents from version 1.0.8 or earlier that update to
1.1.0 move to this folder by themselves, with the same settings. The installation code is in
[`internal/install`](internal/install).

The agent then links itself to your LeakPok account and shows the hand history folders it found
before the first upload. It is available in English, French and Spanish, following the Windows
display language; the language can be changed in the Settings tab.

## Linking the agent to your account

Click **« Link my account »**. The agent shows a short code such as `BCDF-GHJK` and opens your
browser on `https://leakpok.com/link?code=BCDF-GHJK`. Sign in on the site, check that the code is the
same as in the agent, and click **Authorize**. The agent receives its upload token and starts the
first upload. Nothing is typed into the agent, and the code expires after 10 minutes.

This is the OAuth 2.0 device authorization grant (RFC 8628), with no client secret, since an open source
agent could not keep one. The browser address is always built from the server address and the
code checked against its fixed format, never taken from the server's reply. The linking code is in
[`internal/devicelink`](internal/devicelink) and [`internal/api/device.go`](internal/api/device.go).

Each linked computer is listed on leakpok.com/profile (« Linked devices ») and can be revoked
there; the agent then shows « Device unlinked » and offers to link again. **Unlink this device** in
the Settings tab makes the agent forget its token; revoke it on the site too to remove its access.

**I already have a token** (or **Enter a token manually** in Settings) remains as a fallback: paste a
token generated on leakpok.com/profile, section « Desktop import ».

## What the agent reads

Only `.txt` and `.xml` files (hand histories and tournament summaries), in:

| Room | Auto-detected folder |
|---|---|
| Winamax | `Documents\Winamax Poker\accounts\<screen name>\history` |
| Winamax (2025+ client) | `%APPDATA%\winamax\documents\accounts\<screen name>\history` |
| Winamax (AIR client) | `%APPDATA%\wam.*\Local Store\documents\accounts\<screen name>\history` |
| PokerStars | `%LOCALAPPDATA%\PokerStars[.FR/.EU]\HandHistory\<screen name>` |
| PokerStars (tournament summaries) | `%LOCALAPPDATA%\PokerStars[.FR/.EU]\TournSummary\<screen name>` |
| Betclic (legacy client) | `%LOCALAPPDATA%\Betclic Poker.fr\data\<screen name>\History` |
| Pokstats | `%APPDATA%\Pokstats\HandHistory` |

Plus any folder you add yourself in the **Folders** tab. A detected folder can be removed and will
not come back. The full table is in [`internal/hh/detect.go`](internal/hh/detect.go).

## What the agent sends, and when

- While linking: `POST /api/device/start` with the computer name and the agent version, then
  `POST /api/device/poll` every few seconds until you authorize or refuse on the site.
- Once linked (or when you paste a token), the agent asks the server which account it belongs to
  (`GET /api/hh/whoami`): masked email and format, shown in the Settings tab, and **what the account
  may send**. The agent asks again before every upload, and sends no history if the server does not
  answer or gives an answer it does not know:

  | Account | What is sent |
  |---|---|
  | LeakFinder (paid) | the whole history, then the new hands, plus your stars |
  | LeakFinder (free) | the whole history once, when you confirm it, then only the hands you star and your final tables |
  | LeakPok Run only | the hands you star and your final tables, never the list of your files |

- **Final tables** (accounts that do not send everything, when the site accepts them): about 15 minutes after a
  tournament ends, the text of each hand you played at its final table, opponents' screen names included
  (`POST /api/run/starred`, `source: final_table`). On by default; turn it off in Settings. What you played before it
  was first turned on (beyond the last 12 hours), or while it was off, is never sent. The site detects final tables
  itself for accounts that send everything.
- **Starred hands** (Hands tab): the exact text of that one hand, opponents' screen names included, the
  time of the click and, if you fill it in, the number of players left (`POST /api/run/starred`).
  Removing the star removes the hand from your favorites (`POST /api/run/starred/remove`). Every two
  minutes the agent reads back the changes made on the site (`GET /api/run/starred`). No calculation
  is ever started from the agent: you start it on the site.
- With an account that sends its history: right after that, and whenever you add a folder: a full check of every file. The « Send new
  hands » button also checks everything.
- Then every 10 minutes, **if a file has changed** since the last successful upload, and only the
  files modified or created since then are read: a few files during a session, not the whole
  history. Folders where no file was created for 7 days are not even listed. Once a week, when
  you are not playing, a full check catches anything this could miss (for example a file moved
  from another folder on the same disk, which keeps its old dates).
- The agent first announces the SHA-1 fingerprint of each file (`POST /api/hh/manifest`). The
  server replies with the ones it is missing, and only those are sent, as zips
  (`POST /api/hh/upload`).
- Everything goes over HTTPS to `leakpok.com`, authenticated by your upload token (`lfu_…`). The
  token is stored in `%APPDATA%\LeakPok\config.json`, encrypted with Windows DPAPI for your Windows
  user (field `token_dpapi`): another Windows account, or a copy of the file on another computer,
  cannot read it. DPAPI does not protect against a program running under your own Windows account;
  revoking the device on the site does. The token and the linking code are never written to a log.

The Hands tab reads the files your poker room is writing, every few seconds, to list the tournament
hands of the last 12 hours. That list stays on the computer. Your stars are kept in
`%APPDATA%\LeakPok\starred.json` until they are sent, so none is lost when you are offline. Rooms that do
not save each hand on the computer while you play cannot be listed.

**Small icon above the tables.** Click it to list your last tournament hands (five at a time, scroll for
older ones) and star one without opening the agent; click it again to close the list.
Starring a tournament hand (not a spin) asks how many players are left: type the number, or skip. The field
takes the keyboard only once clicked, and gives it back to the table. Another button opens the
agent in a larger window on its Hands tab. The icon appears with
your first finished hand, hides after 8 minutes without a new one, and
does not take the keyboard from the table otherwise. One box at the top of the Hands tab turns it on (default) or
off: nothing on the icon itself closes it. Ctrl + Shift + F opens or closes the list; the Settings tab changes the
shortcut. It shows only your own cards,
position and stack, with the room and tournament name: nothing about opponents, no advice. The shortcut is registered with Windows
(`RegisterHotKey`): the agent does not see what you type.

- GGPoker and CoinPoker restrict third-party tools at the tables: their hands stay in the Hands tab and
  never open or appear in the small window.
- PokerStars forbids ICM calculations while its software is open: the agent does not open LeakPok Run
  until you close it.
- Room rules change. Check those of your room before using the window.

Nothing else leaves the computer: no telemetry, no other files read, no interaction with the poker
client. The only other connection is the update check below, which goes to GitHub and sends nothing
about you.

## Automatic updates

A few minutes after start-up, then every 6 hours, the agent asks GitHub for the latest release of
this repository (`api.github.com/repos/JulienGadanho/leakpok-client/releases/latest`). The LeakPok
server plays no part in it. When a newer version exists, the agent **asks you first** (a question
in its window; if it is in the notification area, a notification invites you to open it). Nothing is
downloaded or started without your yes. It then downloads the new exe next to its own and installs
it only if every check passes:

1. the SHA-256 matches the one published with the release;
2. Windows accepts the Authenticode signature (trusted chain, revocation, timestamp);
3. the signer is **SecureMyData**, with a certificate issued by Microsoft's code signing authority
   (`Microsoft ID Verified CS …`);
4. the version written inside the signed exe is the release's version and is newer than the
   installed one, so an older signed exe cannot be pushed back under a new tag.

It then waits for any upload in progress to finish, swaps the exe in two steps (the current exe
becomes `.old`, the new one takes its place, with retries while an antivirus scans it; if that
fails, the current exe is put back) and restarts. Publishing an update
therefore takes the GitHub account, a manual approval of the release, and the Azure identity that
signs. The checks are in [`internal/update`](internal/update):
`update.go`, `signer.go` and `update_windows.go`; the release workflow replays them on the signed exe before
publishing it.

A new version is always offered; « Later » keeps the current one, and the Settings tab then shows a
link to the new release. Builds you compile yourself are never replaced.

## Verifying the downloaded exe

Each [release](../../releases) contains the signed exe and its SHA-256. In PowerShell:

```
Get-AuthenticodeSignature .\leakpok-agent.exe
Get-FileHash .\leakpok-agent.exe -Algorithm SHA256
```

The status must be `Valid`, the signer `SecureMyData`, and the hash the one shown on the release.

## Building

Exact commands used for the release (Windows, Go and a mingw-w64 gcc for CGo):

```
go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0
goversioninfo -o resource_windows_amd64.syso versioninfo.json
go test ./...
CGO_ENABLED=1 go build -ldflags "-H=windowsgui -s -w" -o leakpok-agent.exe .
```

`goversioninfo` embeds the version resource (product « LeakPok Agent », publisher SecureMyData,
version, copyright), the icon and the Windows manifest (`leakpok-agent.exe.manifest`: runs with the
user's rights, never asks for elevation). The exe is not packed (no UPX). The release exe is then
signed by the CI. More details in [BUILD.md](BUILD.md) (in French).

## Code layout

| Path | Role |
|---|---|
| `main.go` | Entry point: GUI by default, `send` / `detect` / `token` subcommands |
| `internal/gui` | Fyne window (welcome screens, Upload / Hands / Folders / Settings tabs), notification area, brand theme and images |
| `internal/upload` | Upload sequence shared by the CLI and the GUI, automatic upload every 10 minutes |
| `internal/hh` | Hand histories on disk: auto-detected folders, folder walk (full or incremental), format detection from the content, zips |
| `internal/live` | Hands read while you play: growing files, hand summary (every room LeakPok imports) |
| `internal/starred` | Starred hands: local list, sending, changes made on the site |
| `internal/api` | HTTP client: device linking, account rights, manifest, upload, starred hands, token check, retries |
| `internal/devicelink` | « Link my account » polling loop (RFC 8628) and browser address check |
| `internal/update` | Update check on GitHub releases, download, SHA-256, signature and publisher checks, exe replacement |
| `internal/config` | `%APPDATA%\LeakPok\config.json`, server address check, DPAPI token storage, migrations |
| `internal/install` | Self-installation, shortcuts, Installed apps entry, uninstall |
| `internal/i18n` | English, French and Spanish texts, Windows language detection |
| `internal/platform` | Start with Windows (`Run` key), single instance, restart, window kept above the tables, global shortcut |
| `internal/version` | Version number, checked against the tag at release time |
| `internal/testutil` | Test helpers |

`internal/hh/sniff.go` mirrors the format signatures used by the LeakPok server. Any change to the server
parsers must be carried over here; `sniff_test.go` is the safeguard. `internal/live/parse.go` follows the
server's parsers the same way, with `rooms.go` for the rooms other than Winamax and PokerStars.
