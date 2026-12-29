# HomeFS

[![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen?style=flat-square)](/LICENSE)
[![Release](https://github.com/aethiopicuschan/homefs/actions/workflows/release.yaml/badge.svg)](https://github.com/aethiopicuschan/homefs/actions/workflows/release.yaml)
[![CI](https://github.com/aethiopicuschan/homefs/actions/workflows/ci.yaml/badge.svg)](https://github.com/aethiopicuschan/homefs/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/aethiopicuschan/homefs/graph/badge.svg?token=wQFqrxyrgl)](https://codecov.io/gh/aethiopicuschan/homefs)

HomeFS is a minimum filer server for home servers. It supports basic file operations such as upload, download, and delete. It is designed to be lightweight and easy to deploy on home servers, making it a convenient solution for personal file management.

## Supported OS

Only Linux is supported for now. If you want to run it on other OS such as Windows or macOS, please consider using Docker.

## Installation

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

Create `config/config.toml` next to `compose.yaml`. Set `data_dir = "/data"` and add at least one `[[users]]` entry. The host-side `config` directory is mounted read-only at `/config`, so its location is the same on Linux, macOS, and Windows.

```sh
docker compose up --build
```

Uploaded files are stored in the Docker-managed `homefs-data` volume, one directory per user (`/data/<user>` inside the container, see [Users and their files](#users-and-their-files)).

To create the configuration file for Docker, generate a password hash with the image itself and write `config/config.toml` by hand:

```sh
mkdir -p config
docker compose build
printf '%s\n' 'your-password' | docker compose run --rm -T --no-deps homefs hash-password
```

```toml
# config/config.toml
data_dir = "/data"

[[users]]
name = "admin"
password_hash = "$2a$10$..." # output of hash-password
```

The image runs as UID/GID 10001 and listens on port 8080. Check the file with `docker compose run --rm --no-deps homefs check-config`. The configuration is mounted read-only, so `homefs user add` cannot change it from inside the container; add users with `hash-password` and edit the file on the host instead.

## Features

- Web UI that works in any modern browser, including phones. It is shown in Japanese or English depending on the browser language, and follows the system dark mode.
- Upload files and whole folders (button or drag and drop), with per-file progress, cancel, and an overwrite-or-skip prompt on conflicts.
- Download files (with HTTP Range support for resuming and seeking) and download folders as a streamed ZIP archive.
- Preview images, videos, audio, PDFs and text files in the browser.
- Create folders, rename, move and delete files, and search file names recursively.
- Disk usage display.
- Multiple users with bcrypt-hashed passwords. Each user has their own files; users can also share a directory, e.g. with a read-only guest.
- Login rate limiting, CSRF protection, strict Content-Security-Policy, and all file access is sandboxed to the signed-in user's directory (symlinks pointing outside are not followed, so nobody can reach another user's files).
  Failed logins are limited to 5 per 15 minutes per client address and per (user name, client address) pair, so an attacker cannot lock a user out from another address.
- Uploads are written to hidden `.homefs-tmp-*` files and moved into place when complete. Leftovers from a crash that are older than 24 hours are removed at startup and then daily.
- Single static binary with no runtime dependencies. The web UI is embedded.

## Quick start

```sh
# Create ~/.config/homefs/config.toml with a first user.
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

Add more users with `homefs user add`. It asks for the new user's password (twice on a terminal, or as one line from standard input) and appends a `[[users]]` entry to the configuration file. `-read-only` creates a user who can only browse and download, `-home <dir>` sets the user's [home directory](#users-and-their-files) (e.g. to share another user's files), and `-config <file>` selects the file (otherwise the search order below is used). Flags must come before the name. Restart the server to apply the change.

```sh
homefs user add bob                        # files in <data_dir>/bob
homefs user add -read-only -home bob guest # browses bob's files, read-only
```

## Usage

```text
homefs [serve] [-config path] [-listen addr] [-data dir]
homefs <command> [flags]
```

| Command         | Description                                                                           |
| --------------- | ------------------------------------------------------------------------------------- |
| `serve`         | Run the server. This is the default when no command is given.                         |
| `init`          | Create a configuration file with a first user.                                        |
| `user add`      | Add a user to the configuration file (`-read-only`, `-home <dir>`, `-config <file>`). |
| `hash-password` | Read a password and print its bcrypt hash, for adding `[[users]]` entries.            |
| `check-config`  | Load and validate the configuration file and print a summary.                         |
| `version`       | Print the version.                                                                    |
| `help`          | Show the help. `homefs <command> -h` shows the flags of a command.                    |

`serve` stops gracefully on `SIGINT` or `SIGTERM`. `-listen` and `-data` override the values from the configuration file.

## Configuration

HomeFS reads a single TOML file. Without `-config`, the first existing file of this list is used:

1. `$HOMEFS_CONFIG` (if this variable is set, no other location is searched)
2. `$XDG_CONFIG_HOME/homefs/config.toml` (if `XDG_CONFIG_HOME` is set)
3. `~/.config/homefs/config.toml`
4. `/etc/homefs/config.toml`

`homefs init` writes to the first of the first three locations that applies.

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

# Serve HTTPS directly. Set both or neither.
[tls]
cert_file = "/etc/homefs/cert.pem"
key_file = "/etc/homefs/key.pem"

# At least one user is required. Add users with `homefs user add <name>`,
# or generate hashes with `homefs hash-password` and edit the file by hand.
[[users]]
name = "alice"
password_hash = "$2a$10$..."

[[users]]
name = "guest"
password_hash = "$2a$10$..."
read_only = true # can browse and download, but not change anything
home = "alice"   # optional: the directory below data_dir (default: the name)
```

Unknown keys are rejected so that typos are noticed. Run `homefs check-config` after editing the file. The file contains only password hashes, but it is created with mode `0600` anyway. `homefs user add` keeps the existing comments, the file mode and the owner, and checks the result before replacing the file. Restart the server to apply changes. Sessions are kept in memory, so a restart signs everybody out.

## Users and their files

Every user has a home directory below `data_dir` and only sees the files in it: `alice` works in `<data_dir>/alice`, `bob` in `<data_dir>/bob`. HomeFS creates the directories at startup. Paths with `..`, absolute paths and symbolic links cannot leave the home, so users cannot see or change each other's files.

The optional `home` key of a `[[users]]` entry sets the directory name (the default is the user name). It must be a single directory name: no `/` or `\`, not `.` or `..`, and not starting with `.homefs-`. A user name that is not a valid directory name (e.g. `a/b`) requires `home`.

Users with the same `home` share the same files. A typical use is a read-only guest who can browse and download, but not change, the files of another user:

```toml
[[users]]
name = "alice"
password_hash = "$2a$10$..."

[[users]]
name = "family"
password_hash = "$2a$10$..."
read_only = true
home = "alice" # sees alice's files
```

The same with the CLI: `homefs user add -read-only -home alice family`. `homefs check-config` prints the home of every user.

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

An example unit is in [`contrib/homefs.service`](contrib/homefs.service). It runs HomeFS as a dedicated `homefs` user with the configuration in `/etc/homefs/config.toml` and the data in `/var/lib/homefs` (one directory per user, e.g. `/var/lib/homefs/admin`).

```sh
sudo install -m 0755 homefs /usr/local/bin/homefs
sudo useradd --system --home-dir /var/lib/homefs --shell /usr/sbin/nologin homefs
sudo install -d -o root -g homefs -m 0750 /etc/homefs
printf '%s\n' 'your-password' | sudo homefs init -config /etc/homefs/config.toml -data /var/lib/homefs -user admin
sudo chgrp homefs /etc/homefs/config.toml && sudo chmod 0640 /etc/homefs/config.toml
sudo install -m 0644 contrib/homefs.service /etc/systemd/system/homefs.service
sudo systemctl daemon-reload
sudo systemctl enable --now homefs
journalctl -u homefs -f
```

To add a user later, run `sudo homefs user add -config /etc/homefs/config.toml <name>` and then `sudo systemctl restart homefs`. The file keeps its `root:homefs` owner and `0640` mode.

## Development

```sh
go test ./...
```

The server only supports Linux, but everything builds and the tests pass on macOS too. To run the tests on Linux from another OS:

```sh
docker run --rm -v "$PWD":/src -w /src golang:1.27 go test -race ./...
```

Release builds can set the version with `-ldflags "-X github.com/aethiopicuschan/homefs/internal/cli.Version=v1.2.3"`. Otherwise the module version from the build information is shown.
