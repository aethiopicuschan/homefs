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
- Files are stored as ordinary files below `data_dir`, so normal tools can back them up and inspect them. HomeFS does not encrypt them itself; see [Encrypting stored files](#encrypting-stored-files) for encryption by the operating system.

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

Release builds can set the version with `-ldflags "-X github.com/aethiopicuschan/homefs/internal/cli.Version=v1.2.3"`. Otherwise the module version from the build information is shown.
