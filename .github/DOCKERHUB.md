# HomeFS

A small self-hosted file server for your home: a web UI for uploading, downloading and sharing files, in a single static binary.

Source code, issues and the full documentation: **https://github.com/aethiopicuschan/homefs**

## Features

- Web UI for desktop and phones, in English or Japanese (by browser language), with dark mode.
- Upload files and whole folders (drag and drop, progress, overwrite-or-skip on conflicts).
- Download files (with Range support for resuming) and folders as ZIP archives.
- Preview images, videos, audio, PDFs and text files.
- Create folders, rename, move, delete and search.
- Multiple users, each with their own files; read-only users can share a directory with another user.
- Share links for single files with optional expiry, password and download limit. A separate public-only listener serves nothing but share pages, so they can be reached over the Internet through Cloudflare Tunnel or Tailscale Funnel without exposing HomeFS itself.
- Login rate limiting, CSRF protection, a strict Content-Security-Policy, and file access sandboxed to the signed-in user's directory.

## Tags

| Tag                 | Points to                                             |
| ------------------- | ----------------------------------------------------- |
| `latest`            | The most recently published release (not prereleases) |
| `0.1`, `0.1.2`, ... | A release line, or exactly one release                |
| `0.2.0-rc.1`, ...   | A prerelease                                          |

Images are available for `linux/amd64` and `linux/arm64`.

## Quick start

1. Create a password hash:

   ```sh
   printf '%s\n' 'your-password' | docker run --rm -i aethiopicuschan/homefs hash-password
   ```

2. Write `config/config.toml`:

   ```toml
   data_dir = "/data"

   [[users]]
   name = "admin"
   password_hash = "$2a$10$..." # output of hash-password
   ```

3. Start HomeFS with this `compose.yaml` and open `http://<server>:8080`:

   ```yaml
   services:
     homefs:
       image: aethiopicuschan/homefs:latest
       restart: unless-stopped
       ports:
         - "8080:8080"
       environment:
         HOMEFS_CONFIG: /config/config.toml
       volumes:
         - ./config:/config:ro
         - homefs-data:/data

   volumes:
     homefs-data:
   ```

   ```sh
   docker compose up -d
   docker compose run --rm --no-deps homefs check-config
   ```

Each user's files are stored in `/data/<user>`. More users: run `hash-password` again and add another `[[users]]` entry (`read_only = true` for browse-and-download only, `home = "admin"` to share another user's directory), then restart the container.

## Image details

- **Entrypoint:** `homefs`. Without arguments it runs `serve`. Other commands: `hash-password`, `check-config`, `version`, `help`.
- **Configuration:** `HOMEFS_CONFIG=/config/config.toml`. Mount it read-only; `homefs user add` cannot edit it from inside the container.
- **Data:** volume `/data`, owned by the image user. Set `data_dir = "/data"`.
- **User:** runs as UID/GID `10001`. A bind mount for `/data` must be writable by it (`sudo chown 10001:10001 <dir>`).
- **Ports:** `8080` (web UI and API). Optionally `8081` for the public share-link listener (`[public]` in the configuration).
- **Updates:** the web UI shows when a new release is available, but the image cannot update itself (`HOMEFS_DISABLE_SELF_UPDATE=1`). Pull the new tag and recreate the container: `docker compose pull && docker compose up -d`. `check_updates = false` in the configuration turns the check (a request to the GitHub API) off.
- **Licenses:** the license texts of HomeFS, the Go standard library and the bundled Go modules are in `/usr/share/licenses/homefs`.

## Sharing files over the Internet

Keep port 8080 on your LAN. To make share links reachable from the Internet, add a public listener that serves share pages only:

```toml
[public]
listen = "0.0.0.0:8081"           # inside the container; publish it to the host's loopback only
url = "https://share.example.com" # the address of your tunnel
trust_proxy = true
```

Publish it as `"127.0.0.1:8081:8081"` and point `cloudflared` or `tailscale funnel` on the host at `127.0.0.1:8081`, or run `cloudflared` as a second compose service with `service: http://homefs:8081`. Never point a tunnel or a port forward at port 8080. Step-by-step instructions are in the [README](https://github.com/aethiopicuschan/homefs#sharing-over-the-internet-without-exposing-the-server).

## License

MIT. See [LICENSE](https://github.com/aethiopicuschan/homefs/blob/main/LICENSE).
