# HomeFS

[![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen?style=flat-square)](/LICENSE)
[![GitHub Release](https://img.shields.io/github/v/release/aethiopicuschan/homefs?style=flat-square)](https://github.com/aethiopicuschan/homefs/releases)
[![Docker](https://img.shields.io/docker/v/aethiopicuschan/homefs?style=flat-square&sort=semver&label=Docker)](https://hub.docker.com/r/aethiopicuschan/homefs)
[![CI](https://img.shields.io/github/actions/workflow/status/aethiopicuschan/homefs/ci.yaml?branch=main&style=flat-square&label=CI)](https://github.com/aethiopicuschan/homefs/actions/workflows/ci.yaml)
[![codecov](https://img.shields.io/codecov/c/github/aethiopicuschan/homefs?style=flat-square&label=codecov)](https://codecov.io/gh/aethiopicuschan/homefs)

HomeFS is a minimum filer server for home servers. It supports basic file operations such as upload, download, delete and share. It is designed to be lightweight and easy to deploy on home servers, making it a convenient solution for personal file management.

## Supported OS

Only Linux is supported for now. If you want to run it on other OS such as Windows or macOS, please consider using Docker.

## Installation

### Installer

```sh
curl -fsSL https://github.com/aethiopicuschan/homefs/releases/latest/download/install.sh | bash
```

The installer asks what to do and changes nothing before you confirm. The questions are in Japanese for a Japanese locale (`LANG=ja_JP.UTF-8`), in English otherwise.

- **Set HomeFS up as a systemd service** (recommended). This does the steps of [systemd](#systemd) for you:
  1. Installs `/usr/local/bin/homefs`.
  2. Creates the system user `homefs`.
  3. Creates `/etc/homefs/config.toml`, and a first admin user in `/var/lib/homefs/.homefs-users.toml`. It asks for the user's name, the port and the password; an existing configuration is kept.
  4. Installs the units, then enables and starts them. You choose whether admins may [update from the web UI](#from-the-web-ui-admins); without that, only `homefs.service` is installed and the button is turned off.
- **Install only the binary** to `/usr/local/bin/homefs`, then continue with the [Quick start](#quick-start).
- With HomeFS already installed: **update** it to the release of the installer (restarting `homefs.service` if it runs), or **uninstall** it. Uninstalling removes the binary and the units, but keeps `/etc/homefs`, `/var/lib/homefs` and the user `homefs`.

It needs Linux on amd64 or arm64, `curl`, `tar` and `sha256sum`, and root or `sudo`. It installs the release it is attached to: `releases/latest/download/install.sh` installs the latest release, and `releases/download/vX.Y.Z/install.sh` installs vX.Y.Z. You can also set the version for `bash`, not for `curl`: `curl -fsSL .../latest/download/install.sh | HOMEFS_VERSION=vX.Y.Z bash`. The service setup needs a release that includes the systemd units (the first release with the installer, or later). Only files of that release are downloaded from GitHub (the archive, `checksums.txt` and the systemd units), and each must match `checksums.txt`. The binary must also report the expected version. To read the script before running it:

```sh
curl -fsSLO https://github.com/aethiopicuschan/homefs/releases/latest/download/install.sh
less install.sh
bash install.sh
```

### Other ways

```sh
# Install with go install
go install github.com/aethiopicuschan/homefs@latest

# Build from source
git clone git@github.com:aethiopicuschan/homefs.git
cd homefs
go build .
```

or you can download the latest release from the [releases page](https://github.com/aethiopicuschan/homefs/releases)

## Docker

Images for `linux/amd64` and `linux/arm64` are published on Docker Hub as [`aethiopicuschan/homefs`](https://hub.docker.com/r/aethiopicuschan/homefs) for every release:

| Tag | Points to |
| --- | --- |
| `latest` | The most recently published release (not prereleases) |
| `0.1`, `0.1.2`, ... | A release line, or exactly one release |
| `0.2.0-rc.1`, ... | A prerelease |

```sh
docker pull aethiopicuschan/homefs:latest
docker run --rm aethiopicuschan/homefs:latest version
```

To run the published image with the `compose.yaml` of this repository instead of building it, replace `build: .` with `image: aethiopicuschan/homefs:latest` (or a fixed version such as `aethiopicuschan/homefs:0.1.2`). The license texts of HomeFS, the Go standard library and the Go modules compiled into it are in `/usr/share/licenses/homefs` inside the image.

Whether you use the published image or build it yourself, create `config/config.toml` next to `compose.yaml` with `data_dir = "/data"`. The host-side `config` directory is mounted read-only at `/config`, so its location is the same on Linux, macOS, and Windows. The users are kept in the data volume (`/data/.homefs-users.toml`, see [Users and passwords](#users-and-passwords)), so add the first one with the image itself:

```sh
mkdir -p config
printf '%s\n' 'data_dir = "/data"' > config/config.toml
docker compose build   # not needed with `image: aethiopicuschan/homefs:...`
docker compose run --rm --no-deps homefs user add -admin admin   # asks for the password twice
docker compose up -d
```

Uploaded files are stored in the Docker-managed `homefs-data` volume, one directory per user (`/data/<user>` inside the container, see [Users and their files](#users-and-their-files)).

The image runs as UID/GID 10001 and listens on port 8080. Check the setup with `docker compose run --rm --no-deps homefs check-config`. Add more users the same way (`docker compose run --rm --no-deps homefs user add <name>`, then `docker compose restart homefs` or "Restart server" in the web UI), and reset a forgotten password with `docker compose run --rm --no-deps homefs user passwd <name>`, which applies at once. A `config.toml` of an older version that still has `[[users]]` entries keeps working: HomeFS copies them to the volume at startup and, since the file is read-only, asks admins in the log and the web UI to delete them.

The web UI shows when a new release is available, but a container cannot update itself (the image sets `HOMEFS_DISABLE_SELF_UPDATE=1`). Pull the new image instead: `docker compose pull && docker compose up -d` (with `build: .`, check out the new release and run `docker compose up -d --build`). See [Updating](#updating).

## Features

- Web UI that works in any modern browser, including phones. It is shown in Japanese or English depending on the browser language, and follows the system dark mode.
- Upload files and whole folders (button or drag and drop), with per-file progress, cancel, and an overwrite-or-skip prompt on conflicts.
- Download files (with HTTP Range support for resuming and seeking) and download folders as a streamed ZIP archive.
- Preview images, videos, audio, PDFs and text files in the browser.
- Create folders, rename, move and delete files, and search file names recursively.
- A [trash](#trash): deleted files can be restored (also with "Undo" right after deleting) until they are deleted for good after 30 days (configurable), and the web UI warns when the disk is nearly full while the trash holds files.
- Disk usage display.
- A notice in the web UI when a new release is published, and for admins an "Update now" button that installs it (see [Updating](#updating)).
- Share links for single files, with optional expiry, password and download limit. A separate public-only listener lets you share them over the Internet through Cloudflare Tunnel or Tailscale Funnel without exposing HomeFS itself.
- Multiple users with bcrypt-hashed passwords, who can change their own password in the web UI. Admins can restart the server from the web UI, e.g. after editing the configuration. Each user has their own files; users can also share a directory, e.g. with a read-only guest.
- Optionally, sessions in [Redis](#sessions-in-redis), so that restarts and updates sign nobody out and several instances can share them.
- Login rate limiting, CSRF protection, strict Content-Security-Policy, and all file access is sandboxed to the signed-in user's directory (symlinks pointing outside are not followed, so nobody can reach another user's files).
  Failed logins are limited to 5 per 15 minutes per client address and per (user name, client address) pair, so an attacker cannot lock a user out from another address.
- Uploads are written to hidden `.homefs-tmp-*` files and moved into place when complete. Leftovers from a crash that are older than 24 hours are removed at startup and then daily.
- Single static binary with no runtime dependencies. The web UI is embedded.
- The licenses of the software compiled into HomeFS (HomeFS itself, the Go standard library and the Go modules it uses) can be read in the web UI: the "Licenses" badge in the header, or the "Licenses" link below the login form, opens the list with the full license texts. The web UI itself uses no third-party code.
- Files are stored as ordinary files below `data_dir`, so normal tools can back them up and inspect them. HomeFS does not encrypt them itself; see [Encrypting stored files](#encrypting-stored-files) for encryption by the operating system.

## Quick start

```sh
# Create ~/.config/homefs/config.toml, and a first user in the data directory.
# You are asked for the password twice.
homefs init

# Start the server.
homefs
```

Then open <http://localhost:8080> and sign in.

`homefs init` accepts `-config <file>`, `-data <dir>` (default `~/HomeFS`), `-user <name>` (default `$USER`) and `-force` (overwrite an existing file). When standard input is not a terminal, the password is read as a single line, so it can be scripted:

```sh
printf '%s\n' 'your-password' | homefs init -user alice -data /srv/homefs
```

Add more users with `homefs user add`. It asks for the new user's password (twice on a terminal, or as one line from standard input) and adds the user to the [users file](#users-and-passwords). `-read-only` creates a user who can only browse and download, `-admin` a user who can [update HomeFS](#updating) from the web UI, `-home <dir>` sets the user's [home directory](#users-and-their-files) (e.g. to share another user's files), and `-config <file>` selects the configuration file, which tells where `data_dir` is (otherwise the search order below is used). Flags must come before the name. Restart the server to let the new user log in (admins can do that in the web UI, see [Restarting from the web UI](#restarting-from-the-web-ui)).

```sh
homefs user add bob                        # files in <data_dir>/bob
homefs user add -read-only -home bob guest # browses bob's files, read-only
homefs user add -admin carol               # may update HomeFS from the web UI
homefs user passwd bob                     # set a new password for bob
```

Users change their own password in the account menu of the web UI (click the user name in the header).

## Usage

```text
homefs [serve] [-config path] [-listen addr] [-data dir]
homefs <command> [flags]
```

| Command         | Description                                                                                     |
| --------------- | ----------------------------------------------------------------------------------------------- |
| `serve`         | Run the server. This is the default when no command is given.                                   |
| `init`          | Create a configuration file, and a first user (an admin) in the users file.                     |
| `user add`      | Add a user (`-read-only`, `-admin`, `-home <dir>`, `-config <file>`).                           |
| `user passwd`   | Set the password of a user, e.g. a forgotten one (`-config <file>`).                            |
| `hash-password` | Read a password and print its bcrypt hash, for editing the users file by hand.                 |
| `check-config`  | Load and validate the configuration file and the users file, and print a summary.               |
| `update`        | Replace the binary with the latest release from GitHub (Linux only), see [Updating](#updating). |
| `version`       | Print the version.                                                                              |
| `help`          | Show the help. `homefs <command> -h` shows the flags of a command.                              |

`serve` stops gracefully on `SIGINT` or `SIGTERM`. `-listen` and `-data` override the values from the configuration file.

`homefs update` needs no configuration file and ignores `check_updates`; running it is the consent to ask GitHub. It installs only strictly newer releases (never a downgrade) and exits with `0` when it installed an update or there was nothing to do, `1` on errors and `2` on invalid flags.

| Flag              | Description                                                                                                                                                                                                                                                                  |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `-check`          | Only print the running and the latest version (exit status `0` either way).                                                                                                                                                                                                  |
| `-to vX.Y.Z`      | Install this release instead of the latest one. It must be newer than the running version.                                                                                                                                                                                   |
| `-request <file>` | Remove `<file>` and install the latest release if the file names it. Used by `homefs-update.service`: the file is written by the unprivileged server, so symlinks, non-regular files, files over 128 bytes and anything but a release tag are refused, and so is any version other than the latest release on GitHub (looked up by this command). A missing file is not an error. |
| `-restart <unit>` | After installing (and only then), run `systemctl restart <unit>` and wait for it, e.g. `-restart homefs.service`.                                                                                                                                                            |

Environment variables:

| Variable                     | Description                                                                                                                                                                                 |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `HOMEFS_CONFIG`              | Configuration file to use instead of the search path.                                                                                                                                       |
| `HOMEFS_DISABLE_SELF_UPDATE` | A true value (`1`, `true`) turns updating from the web UI and `homefs update` off (set in the Docker image).                                                                                |
| `HOMEFS_UPDATE_REQUEST`      | An absolute path. "Update now" in the web UI then only writes the latest version to this file for a privileged helper to install, see [systemd](#systemd). Set by `contrib/homefs.service`. |

## Configuration

HomeFS reads a single TOML file. Without `-config`, the first existing file of this list is used:

1. `$HOMEFS_CONFIG` (if this variable is set, no other location is searched)
2. `$XDG_CONFIG_HOME/homefs/config.toml` (if `XDG_CONFIG_HOME` is set)
3. `~/.config/homefs/config.toml`
4. `/etc/homefs/config.toml`

`homefs init` writes to the first of the first three locations that applies. The users are not part of this file: see [Users and passwords](#users-and-passwords).

```toml
# Address to listen on. Default ":8080".
listen = ":8080"

# Directory where files are stored (required). "~" is expanded to $HOME.
# Each user's files live in a directory below it, see "Users and their files".
data_dir = "~/HomeFS"

# Maximum upload size in bytes per request. 0 (default) means unlimited.
max_upload_size = 0

# How long a login session stays valid. Default "168h" (7 days).
session_ttl = "168h"

# Trust X-Forwarded-For and X-Forwarded-Proto from a reverse proxy.
# Default false. Only enable it when HomeFS is reachable through the proxy only.
trust_proxy = false

# Look up the latest release on GitHub and show a notice in the web UI when
# it is newer. Default true. false disables every request to GitHub, and with
# it updating from the web UI. See "Updating".
check_updates = true

# Serve HTTPS directly. Set both or neither.
[tls]
cert_file = "/etc/homefs/cert.pem"
key_file = "/etc/homefs/key.pem"

# Optional: a second listener that serves share links only, for a tunnel to
# the Internet. See "Sharing over the Internet without exposing the server".
[public]
listen = "127.0.0.1:8081"         # default "": no public listener
url = "https://share.example.com" # base URL of share links (default "")
trust_proxy = true                # default false

# Optional: keep sessions in Redis instead of memory. See "Sessions in Redis".
[redis]
url = "redis://localhost:6379/0" # default "": sessions are kept in memory
key_prefix = "homefs:"           # default "homefs:"

# Deleted files go to the trash. See "Trash".
[trash]
enabled = true      # default true; false deletes files immediately
retention_days = 30 # default 30; 0 keeps items until the trash is emptied
```

Unknown keys are rejected so that typos are noticed. Run `homefs check-config` after editing the file. HomeFS never writes this file, except once to remove the `[[users]]` entries of an older version (see below); it may be read-only for the server. Restart the server to apply changes, e.g. with "Restart server" in the web UI (see [Restarting from the web UI](#restarting-from-the-web-ui)). Sessions are kept in memory unless [Redis](#sessions-in-redis) is configured, so a restart signs everybody out.

### Users and passwords

The accounts are kept in `<data_dir>/.homefs-users.toml` (mode `0600`), which the server can write, so that users can change their own passwords in the web UI. `homefs init` creates it with a first user, who is an admin; `homefs user add` adds users and `homefs user passwd` sets a new password, e.g. a forgotten one. The file is ordinary TOML and may be edited by hand (generate hashes with `homefs hash-password`):

```toml
[[users]]
name = "alice"
password_hash = "$2a$10$..."
read_only = false
admin = true     # may update HomeFS from the web UI (default false)

[[users]]
name = "guest"
password_hash = "$2a$10$..."
read_only = true # can browse and download, but not change anything
home = "alice"   # optional: the directory below data_dir (default: the name)
```

- To change their password, users click their name in the header, choose "Change password" and enter the current password and the new one twice. Wrong current passwords count toward the same limits as failed logins.
- Changing a password, in the web UI, with `homefs user passwd` or by editing the file, ends every other session of that user at once (also those kept in [Redis](#sessions-in-redis)); the browser that changed it stays signed in. A running server reads the file again when it changes, so a new password needs no restart. New users need a restart, because their home directory is opened at startup. If the file cannot be read after an edit, the server logs a warning and keeps using the users it read before.
- When `root` runs `homefs init`, `homefs user add` or `homefs user passwd`, a new users file gets the owner of `data_dir`, and an existing one keeps its owner and mode, so that the service can still read it.
- The file lives next to the files of the users, so a backup of `data_dir` includes it.

Older versions kept the users as `[[users]]` entries in the configuration file. At startup (and with `homefs user add` and `homefs user passwd`), HomeFS copies them to the users file if it does not exist yet, and removes them from the configuration file, keeping everything else including comments. If it may not write the configuration file (as with the [systemd](#systemd) units and [Docker](#docker)), the entries stay; they are ignored from then on, and HomeFS warns about them in the log at every start and to admins in the web UI until they are deleted by hand. `homefs check-config` tells where the users are read from.

### Restarting from the web UI

Admins (`admin = true`) find "Restart server" in the account menu (click the user name in the header), and in the notice about `[[users]]` entries left in the configuration file. After a confirmation, HomeFS answers, stops gracefully (like on `SIGTERM`: running requests may finish for up to 10 seconds, share links are saved) and executes its binary again with the same arguments and environment, in the same process, so that systemd and Docker keep tracking it. The configuration file, the users file and the certificates are read again, as on any start. The web UI waits for the new process and reloads the page.

- The restart signs everybody out unless sessions are kept in [Redis](#sessions-in-redis), and cancels running uploads and downloads; the confirmation says so.
- It only works on Linux. The account menu of admins tells why it is unavailable otherwise. Nothing needs to be set up: it works with the [systemd](#systemd) units, in [Docker](#docker) and when HomeFS runs by hand.
- Before restarting, HomeFS checks what a start would read: the configuration file (with the `-config`, `-listen` and `-data` flags it runs with), the users file and the TLS certificate. If the server would not start again, e.g. because of an error in the edited configuration, it refuses, keeps running, and the web UI shows the error. Only errors after that check (e.g. the listen address is taken) make the new process exit like on any start; with the systemd units, `Restart=on-failure` starts it again every 5 seconds.
- The API is `POST /api/restart` (admins only, with the `X-HomeFS-Request: 1` header), which answers `202`, or `409` with the error if the server would not start again.

### Sessions in Redis

By default HomeFS keeps its state in memory: the login sessions, unlocked password-protected share links, the counters of failed logins and share unlocks, and the key that signs resume tokens of share downloads. A restart (also for an update) signs everybody out, and several HomeFS processes cannot share it. With a `[redis]` section, HomeFS keeps all of this in Redis (or a compatible server such as Valkey) instead:

```toml
[redis]
url = "redis://localhost:6379/0"
# key_prefix = "homefs:"
```

- `url` is `redis://[user:password@]host[:port][/db]`, `rediss://...` for TLS, or `unix:///path/to/redis.sock[?db=N]`. The password is never logged or printed by `check-config`; the configuration file is created with mode `0600` (`0640` for the [systemd](#systemd) setup).
- Every key starts with `key_prefix`, so that several HomeFS instances or other applications can share a server. HomeFS instances with the same Redis and prefix share their sessions; give them the same `data_dir` too (which holds the users).
- Keys contain only SHA-256 digests of session tokens, user names and client addresses, and every key but the resume token key (`<key_prefix>secret:resume-key`) expires on its own: sessions after `session_ttl`, failure counters 15 minutes after the last failure. Deleting the resume token key only invalidates download resumptions that are in progress. The share links themselves stay in `data_dir`.
- HomeFS does not start while Redis cannot be reached. If Redis goes down while it runs, signing in, the web UI and unlocking shares answer `503 Service Unavailable` (access is denied rather than granted without Redis) until it is back; sessions are not lost. Share links without a password keep working.
- Without `[redis]`, HomeFS makes no connection to Redis at all.

With the [systemd](#systemd) units and a local Redis, let HomeFS start after it with `sudo systemctl edit homefs`:

```ini
[Unit]
After=redis-server.service
Wants=redis-server.service
```

(The unit is called `redis.service` or `valkey.service` on some distributions.)

### Trash

Deleting files or folders in the web UI moves them to the trash of the home (the "Trash" button in the header). From there they can be restored to where they were, deleted permanently one by one, or all at once with "Empty trash". Right after deleting, the notification offers "Undo".

```toml
[trash]
enabled = true      # false: deleting removes files immediately
retention_days = 30 # items are deleted for good after this many days; 0 keeps them until the trash is emptied
```

- The trash is the hidden directory `<home>/.homefs-trash`, one entry per deleted item. Moving a file there is a rename on the same file system, so it is instant even for large folders, but the space is only freed when the item leaves the trash. It is never listed, searched, downloaded or shared.
- Items whose `retention_days` have passed are deleted at startup and then hourly. Changing `retention_days` applies to the items already in the trash, too.
- Users who share a home share its trash; read-only users can look at it, but not restore or delete anything.
- Restoring recreates missing parent folders. An item is not restored over something that has been created at its path in the meantime: rename or move that first.
- Share links of a deleted file end when it is moved to the trash, and stay ended after a restore.
- When more than 90% of the disk is used while the trash holds files, the web UI shows a warning with the size of the trash and a button to open it, and HomeFS logs a warning once.
- With `enabled = false`, items that are in the trash already stay there and can still be managed in the web UI, and are still deleted after `retention_days`.

## Users and their files

Every user has a home directory below `data_dir` and only sees the files in it: `alice` works in `<data_dir>/alice`, `bob` in `<data_dir>/bob`. HomeFS creates the directories at startup. Paths with `..`, absolute paths and symbolic links cannot leave the home, so users cannot see or change each other's files.

The optional `home` key of a user in the [users file](#users-and-passwords) sets the directory name (the default is the user name). It must be a single directory name: no `/` or `\`, not `.` or `..`, and not starting with `.homefs-`. A user name that is not a valid directory name (e.g. `a/b`) requires `home`.

Users with the same `home` share the same files. A typical use is a read-only guest who can browse and download, but not change, the files of another user:

```toml
# <data_dir>/.homefs-users.toml
[[users]]
name = "alice"
password_hash = "$2a$10$..."

[[users]]
name = "family"
password_hash = "$2a$10$..."
read_only = true
home = "alice" # sees alice's files
```

The same with the CLI, which needs no editing: `homefs user add -read-only -home alice family`. `homefs check-config` prints the home of every user.

### Upgrading from a version with a single shared directory

Earlier versions stored all files directly in `data_dir` and showed them to every user. Now files directly in `data_dir` are no longer visible. Nothing is moved automatically. At startup, HomeFS creates the home directory of every user (so `data_dir/alice`, `data_dir/bob`, ... already exist after the first start) and logs a warning listing the entries of `data_dir` that are not the home of any user:

```text
level=WARN msg="data_dir contains entries that are not the home of any user; ..." data_dir=/srv/homefs count=3 entries="notes.txt, photos, todo.md"
```

Stop the server and move **exactly the entries listed in the warning** (up to 10 are listed; `count` tells how many there are, `ls -A` shows all) into the home of the user they belong to. Never move the home directories of the users themselves: moving `bob` into `alice` would give alice access to everything bob uploaded.

```sh
# data_dir = /srv/homefs, the old files belong to alice
cd /srv/homefs
mv -- notes.txt photos todo.md alice/
```

To keep one shared set of files for everybody, move them into one home and give the other users `home = "<that user>"`. If `data_dir` already contains an old top-level folder with the name of a user (e.g. a folder `bob` from the shared directory), it becomes that user's home as it is and is not listed in the warning; check such folders before starting the new version and rename them if they do not belong to that user. With systemd, the files must stay owned by the `homefs` user (`sudo -u homefs mv ...`). With Docker, run the commands inside the volume as the image's user, e.g.:

```sh
docker compose stop homefs
docker compose run --rm --no-deps --entrypoint sh homefs -c \
  'cd /data && mv -- notes.txt photos todo.md alice/'
docker compose up -d
```

## Sharing files

Any user who can change files can create a share link for a single file: select the file and choose **Share** (in the selection bar or the row's action menu). The link can be opened by anyone who has it, without an account. Options:

- **Expires**: after 1 day, 7 days (default), 30 days, or never.
- **Password** (optional): visitors must enter it before they see the file name or can download. Failed attempts are limited to 5 per 15 minutes per client address and per link. (On the public listener with `public.trust_proxy = false`, every visitor seems to come from the tunnel's `127.0.0.1`, so the per-address limit is skipped there and only the per-link limit applies; see below.) Once unlocked, the browser keeps access to that link for one hour.
- **Download limit** (optional): the link stops working after this many downloads.

Links look like `https://share.example.com/share/0b6f6c3e-8d0e-4c4f-9a59-0f2b5f7f2a61`. The ID is a random UUID (version 4, 122 random bits), so links cannot be guessed. The **Shared links** button in the top bar lists the links of your home with their expiry and download count, and lets you copy or revoke them. Links that have reached their download limit stay in the list as **Used up** for 24 hours (see below), so you can still revoke them. Files with active links have a small link badge in the file list. All users of a home see its links; read-only users can list and copy them, but cannot create or revoke them.

Details:

- The share page shows the file name, size, date, expiry and remaining downloads, a download button, and a preview for images, videos, audio, PDFs and text files. With a download limit, the preview is only loaded when the visitor asks for it, because it counts as a download (videos and audio only once playback starts); the page then re-reads the remaining downloads from the server.
- **What counts as a download**: every request for the file from its first byte (no `Range` header, or a range starting at byte 0). On links without a download limit, resuming (a range starting later) is never counted. On links with a limit, every counted download gives the browser a resume cookie (`homefs_resume`, valid for 24 hours, only for that link); requests for a later range are free only with that cookie, and count like a full download without it, so ranges cannot be used to get around the limit. Browsers and download managers that resume a download send the cookie; command-line tools such as `curl -C -` do not, and their resumption counts. A link that has reached its limit still accepts resumptions with the cookie for 24 hours, so the last download can be finished; revoke the link to stop that. An expired link accepts nothing. What remains possible: a visitor holding a resume cookie can fetch the rest of the file again as often as they like during those 24 hours (they already have the file anyway), and some browsers fetch videos in several requests that start at byte 0, so playing a video on a limited link can use up more than one download.
- Download counts of links with a limit are saved before the download starts. Counts of links without a limit are only informational and are saved in batches (within 30 seconds, and when HomeFS stops), so a crash can lose the most recent ones.
- Links follow their file when it (or a folder above it) is renamed or moved in HomeFS. Deleting the file (also to the [trash](#trash)) deletes its links. Files changed outside HomeFS are not tracked: a link to a path that no longer exists stops working.
- Unknown, revoked, expired and used-up links, and links whose file is gone, all get the same "link not available" answer.
- Links are stored in `<data_dir>/.homefs-shares.json` (mode `0600`; `homefs check-config` prints the path). It contains the link IDs in plain text and bcrypt hashes of the passwords: anyone who can read it can download the shared files, so keep it private, and include it in backups if the links should survive a restore. Restarting HomeFS keeps the links, but unlocked password links have to be unlocked again.

### Sharing over the Internet without exposing the server

Share links work on the normal `listen` address, which is usually reachable only in your home network. To make them reachable from the Internet, do **not** expose HomeFS itself. Instead, start a second, public listener that serves nothing but share links, and connect it to the Internet with an outbound tunnel such as [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/) or [Tailscale Funnel](https://tailscale.com/kb/1223/funnel):

```toml
listen = "192.168.1.10:8080"      # web UI: LAN (or localhost) only

[public]
listen = "127.0.0.1:8081"         # share links only; the tunnel forwards here
url = "https://share.example.com" # base URL of the links (scheme and host only)
trust_proxy = true                # take the client address from the tunnel
```

```text
Internet ──► Cloudflare / Tailscale ◄── cloudflared / tailscaled (outbound connection from the server)
                                              │
                                              ▼
                                  127.0.0.1:8081 (/share/<id> only)
```

The public listener answers only `/share/<id>`, `/share/<id>/info`, `/share/<id>/unlock`, `/share/<id>/download` and the five static files of the share page (`/share.js`, `/i18n.js`, `/util.js`, `/style.css`, `/favicon.svg`). Everything else, including the web UI, the login and the whole `/api/`, is a plain `404`, so even a misconfigured tunnel cannot reach your files. The listener always speaks plain HTTP; the tunnel provides HTTPS. Keep it on `127.0.0.1` (HomeFS logs a warning otherwise) so that only the tunnel can reach it and nobody can forge `X-Forwarded-For`. `trust_proxy` under `[public]` applies to the public listener only; like the main setting, it uses the rightmost `X-Forwarded-For` entry for rate limiting and logs, and marks the unlock cookie `Secure` when `X-Forwarded-Proto` is `https`. Set it to `true` with both tunnels below: without it, every visitor has the tunnel's address `127.0.0.1` in the logs, and failed password attempts can only be limited per link, not per visitor (HomeFS logs a warning at startup in that case). `url` is used only to build the links shown in the UI; without it, the UI shows links to the address you are using and marks them as reachable only on your local network. Share IDs are replaced with `[redacted]` in the request logs.

Rules:

- **Never point a tunnel, a reverse proxy for the Internet or a router port forwarding at the main `listen` address.** Keep `listen` on your LAN address or `127.0.0.1`.
- The router needs no port forwarding: both tunnels connect outwards from the server.
- `public.listen` must differ from `listen`.

#### Cloudflare Tunnel

You need a domain on Cloudflare. Install [`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) on the HomeFS server, then:

```sh
cloudflared tunnel login
cloudflared tunnel create homefs-share
cloudflared tunnel route dns homefs-share share.example.com
```

`/etc/cloudflared/config.yml` (copy the credentials file that `tunnel create` printed to `/etc/cloudflared/`):

```yaml
tunnel: homefs-share
credentials-file: /etc/cloudflared/<tunnel-id>.json

ingress:
  # Only share links and the files of the share page. The public listener
  # already answers 404 to everything else; this is defence in depth.
  - hostname: share.example.com
    path: ^/(share/|share\.js$|i18n\.js$|util\.js$|style\.css$|favicon\.svg$)
    service: http://127.0.0.1:8081
  - service: http_status:404
```

```sh
cloudflared tunnel ingress validate
sudo cloudflared service install   # runs it as the systemd unit cloudflared.service
sudo systemctl enable --now cloudflared
```

Set `public.url = "https://share.example.com"` and `public.trust_proxy = true`, and restart HomeFS. `cloudflared` adds the visitor's address to `X-Forwarded-For` (and `Cf-Connecting-IP`) and sets `X-Forwarded-Proto: https`. Optionally add a rate limiting rule in the Cloudflare dashboard (Security → WAF) for `/share/*/unlock`.

#### Tailscale Funnel

Funnel publishes a port of a machine in your tailnet on `https://<machine>.<tailnet>.ts.net`. Enable HTTPS certificates and Funnel for the tailnet (see the [Funnel documentation](https://tailscale.com/kb/1223/funnel)), then run on the HomeFS server:

```sh
sudo tailscale funnel --bg 8081    # https://<machine>.<tailnet>.ts.net/ -> http://127.0.0.1:8081
tailscale funnel status
# to stop it: sudo tailscale funnel --https=443 off
```

`--bg` keeps the configuration across restarts of `tailscaled`, so no extra service is needed. Funnel can only listen on ports 443, 8443 and 10000; to use another one, add `--https=8443` and put the port into the URL. Set `public.url = "https://<machine>.<tailnet>.ts.net"` (plus `:8443` or `:10000` if used) and `public.trust_proxy = true`: `tailscaled` sets `X-Forwarded-For` and `X-Forwarded-Proto`. Check the `remote` address in the HomeFS request log after the first visit to confirm that it is the visitor's address. Do not run `tailscale serve` or `tailscale funnel` for port 8080.

#### Docker

Inside a container, `127.0.0.1` is the container itself, so set `public.listen = "0.0.0.0:8081"` there (the loopback warning is expected) and publish the port to the host's loopback only, e.g. `- "127.0.0.1:8081:8081"` under `ports:` in `compose.yaml`, and point `cloudflared` or `tailscale funnel` on the host at `127.0.0.1:8081`. Alternatively, run `cloudflared` as a second service in the same compose project with `service: http://homefs:8081` and do not publish port 8081 at all. In both cases, keep the published main port on the LAN (e.g. `- "192.168.1.10:8080:8080"`).

## Reverse proxy and HTTPS

Do not expose HomeFS over plain HTTP outside your home network. Either set `[tls]` to let HomeFS serve HTTPS itself, or put it behind a reverse proxy that terminates TLS.

Behind a reverse proxy:

- Set `trust_proxy = true` so that the client address (used for login rate limiting and logs) is taken from `X-Forwarded-For`, and the session cookie is marked `Secure` when `X-Forwarded-Proto` is `https`.
- Make sure HomeFS itself is not reachable directly (for example `listen = "127.0.0.1:8080"`), otherwise clients can forge those headers.
- HomeFS uses the **rightmost** `X-Forwarded-For` entry, i.e. the address appended by the proxy that talks to HomeFS. Entries further left come from the client and are ignored, so forged headers cannot bypass login rate limiting. This assumes exactly one proxy in front of HomeFS that appends the client address (nginx `$proxy_add_x_forwarded_for`, Caddy and Traefik do this by default). With a chain of proxies, configure the outermost ones not to forward client-supplied `X-Forwarded-For` values, or the client address seen by HomeFS will be that of an inner proxy.
- Disable request body size limits and buffering in the proxy for large uploads, and raise its timeouts. Use `max_upload_size` in HomeFS to limit uploads instead.
- The UI uses relative URLs, so it can be served under a path prefix if the proxy strips the prefix.

Example for Caddy:

```text
files.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Example for nginx:

```nginx
server {
    listen 443 ssl;
    server_name files.example.com;
    # ssl_certificate ...; ssl_certificate_key ...;

    client_max_body_size 0;
    proxy_request_buffering off;
    proxy_buffering off;
    proxy_read_timeout 1h;
    proxy_send_timeout 1h;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## systemd

The example units in [`contrib/`](contrib/) run HomeFS as a dedicated `homefs` user with the configuration in `/etc/homefs/config.toml` and the data in `/var/lib/homefs` (one directory per user, e.g. `/var/lib/homefs/admin`):

- [`homefs.service`](contrib/homefs.service) runs the server, heavily sandboxed (`ProtectSystem=strict`, no capabilities, writes only to `/var/lib/homefs`).
- [`homefs-update.path`](contrib/homefs-update.path) and [`homefs-update.service`](contrib/homefs-update.service) install updates started with "Update now" in the web UI, see below. If you leave them out, also turn the button off as described [below](#how-updates-from-the-web-ui-work-with-these-units); otherwise "Update now" only leaves a request that nothing installs.

```sh
sudo install -m 0755 homefs /usr/local/bin/homefs
sudo useradd --system --home-dir /var/lib/homefs --shell /usr/sbin/nologin homefs
sudo install -d -o root -g homefs -m 0750 /etc/homefs
sudo install -d -o homefs -g homefs -m 0750 /var/lib/homefs
printf '%s\n' 'your-password' | sudo homefs init -config /etc/homefs/config.toml -data /var/lib/homefs -user admin
sudo chgrp homefs /etc/homefs/config.toml && sudo chmod 0640 /etc/homefs/config.toml
sudo install -m 0644 contrib/homefs.service contrib/homefs-update.service contrib/homefs-update.path /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now homefs.service homefs-update.path
journalctl -u homefs -f
```

`homefs init` puts the first user into `/var/lib/homefs/.homefs-users.toml`, owned by `homefs` like the directory. To add a user later, run `sudo homefs user add -config /etc/homefs/config.toml <name>` and then `sudo systemctl restart homefs`; to reset a password, `sudo homefs user passwd -config /etc/homefs/config.toml <name>` (no restart needed). The configuration keeps its `root:homefs` owner and `0640` mode, and the service cannot change it.

### How updates from the web UI work with these units

The server never gets write access to its own binary: `/usr/local/bin/homefs` stays owned by root and read-only for `homefs.service`. Instead, the work is split:

1. `homefs.service` sets `HOMEFS_UPDATE_REQUEST=/var/lib/homefs/.homefs-update-request`. When an admin clicks "Update now", HomeFS checks that the latest release is newer than the running one and only writes its version (e.g. `v1.2.3`) to that file. Names starting with `.homefs-` are reserved, so the file can never clash with a user's home directory.
2. `homefs-update.path` notices the file and starts `homefs-update.service`, which runs `/usr/local/bin/homefs update -request /var/lib/homefs/.homefs-update-request -restart homefs.service` as root, with the binary that is already installed.
3. That command removes the request, then asks GitHub for the latest release itself and refuses the request unless it names exactly that release and it is newer than the installed one. It then downloads the release from GitHub, verifies it against `checksums.txt` and the version the new binary reports, replaces `/usr/local/bin/homefs` (keeping its owner and mode) and runs `systemctl restart homefs.service`. The web UI waits for the restart and reloads.

So a compromised HomeFS process can at most ask for an update to the genuine latest release from GitHub; it cannot choose what gets installed (no prerelease, no older release, no downgrade). `homefs-update.service` is sandboxed as well, but needs network access to GitHub, write access to `/usr/local/bin` and `/var/lib/homefs`, and access to systemd for the restart. Its output is in the journal:

```sh
journalctl -u homefs-update
```

If the web UI waits for a restart that does not come, check that `homefs-update.path` is enabled (`systemctl status homefs-update.path`) and look at `journalctl -u homefs-update`. While `/var/lib/homefs/.homefs-update-request` exists, "Update now" answers that an update is already in progress; `sudo systemctl start homefs-update.path` processes it, or delete it with `sudo rm /var/lib/homefs/.homefs-update-request`.

To turn updates from the web UI off (also needed if you did not install the two update units), disable the path unit and clear the variable with a drop-in. An empty value turns it off; do not write a bare `Environment=`, which would also drop `HOMEFS_CONFIG`:

```sh
sudo systemctl disable --now homefs-update.path
sudo systemctl edit homefs
# add these two lines in the editor:
#   [Service]
#   Environment=HOMEFS_UPDATE_REQUEST=
sudo systemctl restart homefs
```

HomeFS then tries to replace `/usr/local/bin/homefs` itself, which this unit does not allow, so the web UI explains how to update by hand. Setting `check_updates = false` (and restarting HomeFS) works too, but also turns off the notice about new releases.

To update from the command line instead, run `sudo homefs update` and then `sudo systemctl restart homefs` (or `sudo homefs update -restart homefs.service`), see [Updating](#updating).

## Updating

When someone is signed in to the web UI, HomeFS asks GitHub for the latest release (`https://api.github.com/repos/aethiopicuschan/homefs/releases/latest`, which excludes prereleases) and highlights the version badge in the header if it is newer than the running one; clicking the highlighted badge updates (see below) or explains how to. Nothing is fetched at startup; the answer is cached for 6 hours (failed checks for 15 minutes). To check right away, click the version badge while it is not highlighted: HomeFS then asks GitHub again regardless of the cache (at most once a minute for the whole server; a click within that minute shows the last answer) and tells you whether you are up to date. The request tells GitHub your IP address and, in the `User-Agent`, the HomeFS version. Set `check_updates = false` to turn the check off; HomeFS then makes no outbound requests at all.

### From the web UI (admins)

Users with `admin = true` (`homefs user add -admin`, and the user created by `homefs init`) can update from the web UI: clicking the highlighted version badge (or the "Update now" button of the update dialog) asks for confirmation and starts the update. HomeFS then downloads `homefs_<version>_linux_<arch>.tar.gz` and `checksums.txt` of the release from GitHub, refuses the archive unless its SHA-256 matches `checksums.txt`, checks that the new binary reports the expected version, and atomically replaces the executable, keeping its permissions and owner. **Sessions are kept in memory, so everybody is signed out by the restart** (unless they are kept in [Redis](#sessions-in-redis)). Only a strictly newer release is installed, and only one update runs at a time. `admin` is independent of `read_only`.

Who installs the update depends on how HomeFS runs:

- **With the [systemd](#systemd) units** (`HOMEFS_UPDATE_REQUEST` is set), the server only asks the root-run `homefs-update.service` to install the latest release and restart it; the binary stays read-only for the server.
- **Otherwise**, HomeFS replaces its own executable, shuts down gracefully and starts the new binary in the same process (same PID, so supervisors keep tracking it). This needs the user running HomeFS to be able to write to the directory of its executable (symlinks are resolved), for example when you run your own build from your home directory. Keep in mind that anybody who takes over the HomeFS process could then replace the binary too.

Updating from the web UI is only offered when all of these hold; otherwise the web UI explains how to update by hand, and the reason is logged at startup if there are admins:

- HomeFS runs on Linux from a published release binary (or `go install ...@vX.Y.Z`), not a development build (`homefs version` prints `dev`).
- `check_updates` is not `false`, and the environment variable `HOMEFS_DISABLE_SELF_UPDATE` is not set to a true value (the Docker image sets it).
- The server can write to the directory of `HOMEFS_UPDATE_REQUEST` if it is set, or else to the directory of its executable.

### From the command line

`homefs update` does the same as the web UI, without a configuration file: it looks up the latest release, and if it is newer than the running binary, downloads and verifies it and replaces the binary. Run it as the owner of the binary, then restart HomeFS:

```sh
sudo homefs update -check     # only show the running and the latest version
sudo homefs update            # install the latest release
sudo systemctl restart homefs # or: sudo homefs update -restart homefs.service
```

`-to vX.Y.Z` installs a specific release instead, as long as it is newer than the installed one. See [Usage](#usage) for all flags.

### By hand

On other platforms, or to check the download yourself, download the archive for your architecture from the [releases page](https://github.com/aethiopicuschan/homefs/releases), check it against `checksums.txt` (`sha256sum --ignore-missing -c checksums.txt`), and replace the binary:

```sh
tar -xzf homefs_vX.Y.Z_linux_amd64.tar.gz
sudo install -m 0755 homefs_vX.Y.Z_linux_amd64 /usr/local/bin/homefs
sudo systemctl restart homefs
```

With Docker, pull the new image: `docker compose pull && docker compose up -d` (or `docker pull aethiopicuschan/homefs:latest` and recreate the container). Images never update themselves.

## Encrypting stored files

HomeFS stores uploads as ordinary files: anybody who gets the disk, a copy of it or a backup of `data_dir` can read them. To protect them, let Linux encrypt the storage. HomeFS needs no changes for this, and Range downloads, previews, ZIP downloads and search keep working, with little overhead on CPUs with AES instructions. On CPUs without them (e.g. Raspberry Pi 4 and older, some low-end ARM boards), the default AES ciphers are much slower; compare with `cryptsetup benchmark` and consider Adiantum, see below. The recipes below use the [systemd](#systemd) setup with the data in `/var/lib/homefs`.

|                                  | LUKS2 (whole disk or partition)                                          | fscrypt (only the data directory)                                                        |
| -------------------------------- | ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------- |
| Requires                         | A separate disk or partition, which is formatted (existing data is lost) | An existing ext4 file system; no reformatting                                            |
| Encrypted                        | Everything: file contents, names, sizes, the directory tree, free space  | File contents and file names                                                             |
| Visible to someone with the disk | Only that it is an encrypted LUKS volume and its size                    | File sizes, approximate name lengths, timestamps, owners and permissions, directory tree |
| Unlocking                        | At boot (passphrase or TPM2) or by hand                                  | By hand after every boot                                                                 |

Both protect the data only while it is locked: a stolen or discarded disk, or a server that is switched off. While the server runs with the data unlocked, root and anybody who breaks into the server can read all files as usual, and HomeFS users see their files as before. With TPM2 auto-unlock, a stolen server unlocks itself at boot, so only a disk that was taken out of it is protected.

Only `data_dir` is encrypted. If the root file system is not encrypted (always with fscrypt, and with LUKS on a separate data disk), file names can end up in logs there: HomeFS logs the path when a ZIP download fails, and the web UI sends paths in the query string (`?path=...`), which reverse proxies such as nginx and Caddy write to their access logs. File contents that were read or uploaded can also end up in swap. If this matters, use encrypted swap (or none) and leave query strings out of the proxy access logs.

[gocryptfs](https://nuetzlich.net/gocryptfs/) (FUSE, works on any file system, mounted with `-allow_other` so that the `homefs` user can use it) is another option that is not described here.

### LUKS2 on a separate disk or partition

`luksFormat` and `mkfs.ext4` erase the partition. Replace `/dev/sdX1` with your partition and check it twice (`lsblk -f`). If `/var/lib/homefs` already contains files, stop HomeFS and move them away first (`sudo systemctl stop homefs && sudo mv /var/lib/homefs /var/lib/homefs.old`), and copy them back with `sudo cp -a /var/lib/homefs.old/. /var/lib/homefs/` after mounting. Then delete the old copy; deleted files can stay readable on the old disk until they are overwritten.

```sh
sudo apt install cryptsetup
sudo apt install systemd-cryptsetup                # only on distributions that ship it separately, e.g. Debian 13
sudo cryptsetup luksFormat --type luks2 /dev/sdX1  # type YES and choose a passphrase
# on CPUs without AES instructions, use Adiantum instead (Linux 5.0 or newer):
# sudo cryptsetup luksFormat --type luks2 --cipher xchacha12,aes-adiantum-plain64 /dev/sdX1
sudo cryptsetup open /dev/sdX1 homefs-data
sudo mkfs.ext4 -L homefs-data /dev/mapper/homefs-data
sudo cryptsetup luksUUID /dev/sdX1                 # prints the UUID used below
```

Add the volume to `/etc/crypttab` and the file system to `/etc/fstab`. The options depend on how the volume is unlocked, see below; this is the variant that asks for the passphrase at boot:

```text
# /etc/crypttab
homefs-data UUID=<uuid> none luks
```

```text
# /etc/fstab
/dev/mapper/homefs-data /var/lib/homefs ext4 defaults 0 2
```

Mount it and give it to the `homefs` user (create the user first, see [systemd](#systemd)), then continue with the steps from the systemd section:

```sh
sudo install -d /var/lib/homefs
sudo systemctl daemon-reload
sudo mount /var/lib/homefs
sudo chown homefs:homefs /var/lib/homefs && sudo chmod 0750 /var/lib/homefs
```

The `lost+found` directory at the top of the file system is expected; HomeFS ignores it.

**HomeFS must never start on the empty directory underneath the mount point**, otherwise it creates the user homes there and new uploads end up unencrypted on the root file system. The example unit takes care of this: `StateDirectory=homefs` makes systemd treat `/var/lib/homefs` as if it was listed in `RequiresMountsFor=`, so `homefs.service` requires and waits for the mount from `/etc/fstab`, and stopping the mount stops HomeFS. This only works with the `/etc/fstab` entry. If you keep the data in another directory (e.g. `data_dir = "/srv/homefs"`, also listed in `ReadWritePaths=`), add the dependency yourself with `sudo systemctl edit homefs`:

```ini
[Unit]
RequiresMountsFor=/srv/homefs
```

#### Unlocking a server without a screen

1. **Passphrase at boot.** The `/etc/crypttab` line above makes systemd ask for the passphrase on the console during boot, and the boot waits until it is entered. This needs a keyboard and screen, a serial console or a remote console (IPMI, a KVM over IP).
2. **TPM2 auto-unlock.** The key is sealed into the TPM of the server, so the volume unlocks without a passphrase as long as the disk stays in this machine and the measured boot state (PCR 7, the Secure Boot state, by default) does not change. Enroll the TPM (this asks for the passphrase) and change the `/etc/crypttab` line:

   ```sh
   sudo apt install tpm2-tools   # pulls in the TPM2 libraries that systemd loads; not installed by default on Debian and Ubuntu
   sudo systemd-cryptenroll --tpm2-device=auto /dev/sdX1
   ```

   With `--tpm2-with-pin=yes`, the TPM also asks for a PIN at boot, so a stolen server does not unlock by itself.

   ```text
   # /etc/crypttab
   homefs-data UUID=<uuid> none luks,tpm2-device=auto
   ```

   Keep the passphrase slot: if the TPM refuses to unseal (firmware update, Secure Boot changes, a new mainboard), systemd falls back to asking for it.

3. **By hand after boot.** The system boots without the volume, and HomeFS is started after logging in (e.g. over SSH). Mark both entries `noauto` and do not enable HomeFS at boot:

   ```text
   # /etc/crypttab
   homefs-data UUID=<uuid> none luks,noauto
   ```

   ```text
   # /etc/fstab
   /dev/mapper/homefs-data /var/lib/homefs ext4 noauto,nofail 0 2
   ```

   ```sh
   sudo systemctl disable homefs
   # after every boot:
   sudo systemctl start homefs   # asks for the passphrase, unlocks, mounts and starts HomeFS
   ```

   To lock the data again, stop HomeFS, unmount and close the volume: `sudo systemctl stop homefs var-lib-homefs.mount 'systemd-cryptsetup@homefs\x2ddata.service'`.

#### Keeping the data recoverable

If the LUKS header at the start of the partition is damaged, or every passphrase is lost, the data cannot be recovered. Add a second key, e.g. a long recovery passphrase or a generated recovery key, and keep it somewhere other than the server:

```sh
sudo cryptsetup luksAddKey /dev/sdX1             # another passphrase
sudo systemd-cryptenroll --recovery-key /dev/sdX1 # or a generated recovery key
```

Back up the header and store the file away from the server (`cryptsetup luksHeaderRestore` writes it back). Together with any passphrase that was valid when the backup was taken, it unlocks the disk, so protect it like the passphrase and make a new backup after changing keys:

```sh
sudo cryptsetup luksHeaderBackup /dev/sdX1 --header-backup-file homefs-luks-header.img
```

### fscrypt on an existing ext4 file system

[fscrypt](https://github.com/google/fscrypt) encrypts single directories of an ext4 file system: the contents and names of all files below `/var/lib/homefs` are encrypted, the rest of the file system stays as it is. The directory has to be **empty** when it is encrypted, so do this after creating the `homefs` user and **before** `systemctl enable --now homefs` in the [systemd](#systemd) section. For existing data, stop HomeFS, move the directory away (`sudo mv /var/lib/homefs /var/lib/homefs.old`), and copy the files back into the encrypted directory with `sudo cp -a /var/lib/homefs.old/. /var/lib/homefs/` afterwards. Then delete the old copy; deleted files can stay readable on the disk until they are overwritten.

Check that the file system supports it. `/var/lib/homefs` must be on ext4, and `/sys/fs/ext4/features/encryption` must exist. On kernels older than 5.5, the block size of the file system must also equal the page size (4096 on most systems):

```sh
findmnt -n -o SOURCE,FSTYPE,TARGET --target /var/lib   # e.g. /dev/sdX2 ext4 /
ls /sys/fs/ext4/features/encryption
sudo tune2fs -l /dev/sdX2 | grep -E 'features|Block size'
getconf PAGE_SIZE
```

Enable encryption on the file system (this works while it is mounted, and cannot easily be undone), then set up fscrypt. If this file system also holds `/boot`, GRUB older than 2.04 cannot boot from it any more after this.

```sh
sudo tune2fs -O encrypt /dev/sdX2
sudo apt install fscrypt
sudo fscrypt setup             # creates /etc/fscrypt.conf and /.fscrypt; answer "N" (only root creates metadata)
# only if /var/lib is on a separate file system, e.g. mounted at /var:
# sudo fscrypt setup /var
```

On CPUs without AES instructions, change the `"contents"` and `"filenames"` entries in `/etc/fscrypt.conf` to `"Adiantum"` (Linux 5.0 or newer) before running `fscrypt encrypt`. The setting applies to directories encrypted afterwards.

Create the empty data directory and encrypt it with a passphrase (asked twice):

```sh
sudo install -d -o homefs -g homefs -m 0750 /var/lib/homefs
sudo fscrypt encrypt /var/lib/homefs --source=custom_passphrase --name=homefs
sudo fscrypt status /var/lib/homefs
```

`fscrypt status` should show `policy_version:2`. With version 2 policies, the key is added to the file system, not to the session of the user who unlocks it, so after root unlocks the directory, the `homefs` service user can use it like any other directory. Now run `homefs init` and start HomeFS as described in the systemd section.

After every boot, the directory is locked: the names below it are random characters, and HomeFS exits with `required key not available` without writing anything. Unlock it, then start HomeFS:

```sh
sudo fscrypt unlock /var/lib/homefs
sudo systemctl start homefs
```

If the unit stays enabled, systemd retries the failed start every 5 seconds (`Restart=on-failure`), so HomeFS also comes up by itself shortly after the unlock. To start it only by hand, run `sudo systemctl disable homefs`. To lock the directory again without a reboot, stop HomeFS first, because files that are still open keep it unlocked:

```sh
sudo systemctl stop homefs
sudo fscrypt lock /var/lib/homefs
```

The encryption keys are stored, protected by the passphrase, in `/.fscrypt` (or `.fscrypt` at the top of the file system holding `/var/lib/homefs`). If this directory is lost, the files cannot be decrypted even with the passphrase, so include it in your backups. To add a second passphrase for recovery, create a protector and add it to the policy (the IDs come from `sudo fscrypt status /`). If `/var/lib/homefs` is not on the root file system, use its mount point (`findmnt -n -o TARGET --target /var/lib/homefs`, e.g. `/var`) instead of `/` in all three places:

```sh
sudo fscrypt metadata create protector / --source=custom_passphrase --name=homefs-recovery
sudo fscrypt metadata add-protector-to-policy --protector=/:<protector-id> --policy=/:<policy-id>
```

### Docker

The `homefs-data` volume from `compose.yaml` is stored in `/var/lib/docker/volumes`, outside of `/var/lib/homefs`. Either encrypt all of `/var/lib/docker` (e.g. mount a LUKS volume there, and make sure `docker.service` starts only after the mount with `RequiresMountsFor=/var/lib/docker`), or replace the named volume with a bind mount of a directory on the encrypted storage, e.g. a LUKS volume mounted at `/srv/homefs-data` (or a directory encrypted with fscrypt):

```yaml
# compose.yaml
volumes:
  # ... the config bind mount stays as it is
  - type: bind
    source: /srv/homefs-data
    target: /data
    bind:
      create_host_path: false
```

Also remove the `homefs-data` entry under the top-level `volumes:` of `compose.yaml`, so that it is clear that no data is stored in a named volume any more.

Leave the mount point owned by root (`sudo install -d -m 0755 /srv/homefs-data`) and give only the mounted file system to the user of the image: after mounting, `sudo chown 10001:10001 /srv/homefs-data`. If the container ever starts before the file system is mounted, HomeFS fails with `permission denied` instead of writing to the unencrypted directory underneath. Start the container only after the storage is mounted or unlocked; a container that was started earlier keeps seeing the directory underneath until it is restarted.

### Backups

Encryption of the disk does not carry over to copies: backups of `data_dir` contain the files in plain text, unless the backup tool encrypts them. Use a tool with encrypted repositories, e.g. [restic](https://restic.net/) (always encrypted) or [Borg](https://www.borgbackup.org/) with one of its `repokey` encryption modes, and keep the repository password somewhere other than the server.

## Development

```sh
go test ./...
```

The server only supports Linux, but everything builds and the tests pass on macOS too. To run the tests on Linux from another OS:

```sh
docker run --rm -v "$PWD":/src -w /src golang:1.27 go test -race ./...
```

The license list shown in the web UI is generated from the module graph into `internal/licenses/generated/licenses.json` and embedded in the binary. Regenerate it whenever the dependencies change (adding, removing or upgrading a module):

```sh
go generate ./internal/licenses
```

The pre-commit hook and CI run `go run ./internal/licenses/gen -check`, and a test does the same check; each fails while the committed file is out of date. The generator needs the dependencies in the module cache (`go mod download`) and fails on a license it does not recognize, so that a person checks it.

Release builds can set the version with `-ldflags "-X github.com/aethiopicuschan/homefs/internal/cli.Version=v1.2.3"`. Otherwise the module version from the build information is shown.
