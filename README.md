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
1.0.9 move to this folder by themselves, with the same settings. The installation code is in
[`internal/install`](internal/install).

The agent then asks for your upload token and shows the hand history folders it found before the
first upload. It is available in English, French and Spanish, following the Windows display language;
the language can be changed in the Settings tab.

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

- When you paste your token, the agent has the server check it (`GET /api/hh/whoami`), which
  replies with the account it is linked to (format and email, shown in the Settings tab).
- Right after that, and whenever you add a folder: a full check of every file. The « Send new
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
  token is stored in `%APPDATA%\LeakPok\config.json` and is never written to a log.

Nothing else leaves the computer: no telemetry, no other files read, no interaction with the poker
client. The only other connection is the update check below, which goes to GitHub and sends nothing
about you.

## Automatic updates

A few minutes after start-up, then every 6 hours, the agent asks GitHub for the latest release of
this repository (`api.github.com/repos/JulienGadanho/leakpok-client/releases/latest`). The LeakPok
server plays no part in it. When a newer version exists, the agent downloads it next to its own exe
and installs it only if every check passes:

1. the SHA-256 matches the one published with the release;
2. Windows accepts the Authenticode signature (trusted chain, revocation, timestamp);
3. the signer is **SecureMyData**, with a certificate issued by Microsoft's code signing authority
   (`Microsoft ID Verified CS …`);
4. the version written inside the signed exe is the release's version and is newer than the
   installed one, so an older signed exe cannot be pushed back under a new tag.

It then waits for any upload in progress to finish, swaps the exe and restarts. Publishing an update
therefore takes the GitHub account, a manual approval of the release, and the Azure identity that
signs. The checks are in [`internal/update`](internal/update):
`update.go`, `signer.go` and `update_windows.go`; the release workflow replays them on the signed exe before
publishing it.

The **Install updates automatically** box in the Settings tab turns this off: the agent then only
shows a link to the new release. Builds you compile yourself are never replaced.

## Verifying the downloaded exe

Each [release](../../releases) contains the signed exe and its SHA-256. In PowerShell:

```
Get-AuthenticodeSignature .\leakpok-agent.exe
Get-FileHash .\leakpok-agent.exe -Algorithm SHA256
```

The status must be `Valid`, the signer `SecureMyData`, and the hash the one shown on the release.

## Building

See [BUILD.md](BUILD.md) (in French).

## Code layout

| Path | Role |
|---|---|
| `main.go` | Entry point: GUI by default, `send` / `detect` / `token` subcommands |
| `internal/gui` | Fyne window (welcome screens, Upload / Folders / Settings tabs), notification area, brand theme and images |
| `internal/upload` | Upload sequence shared by the CLI and the GUI, automatic upload every 10 minutes |
| `internal/hh` | Hand histories on disk: auto-detected folders, folder walk (full or incremental), format detection from the content, zips |
| `internal/api` | HTTP client: manifest, upload, token check, retries |
| `internal/update` | Update check on GitHub releases, download, SHA-256, signature and publisher checks, exe replacement |
| `internal/config` | `%APPDATA%\LeakPok\config.json`, migrations |
| `internal/install` | Self-installation, shortcuts, Installed apps entry, uninstall |
| `internal/i18n` | English, French and Spanish texts, Windows language detection |
| `internal/platform` | Start with Windows (`Run` key), single instance, restart |
| `internal/version` | Version number, checked against the tag at release time |
| `internal/testutil` | Test helpers |

`internal/hh/sniff.go` mirrors the format signatures used by the LeakPok server. Any change to the server
parsers must be carried over here; `sniff_test.go` is the safeguard.
