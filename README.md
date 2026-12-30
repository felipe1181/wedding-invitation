# Wedding invitation

An animated wedding invitation with one private link per family, RSVP, and a small panel for the couple.
One Go binary renders everything on the server and stores its data in a SQLite file. The interface is in Portuguese; code and docs are in English.

## Screenshots

All names, dates and places below are fictional, and the map is an illustration.

![Invitation on a computer: names, date, place and map in the first view](docs/screenshots/desktop-invitation.jpg)

| Sealed letter | Invitation | RSVP |
| --- | --- | --- |
| ![Sealed envelope on a phone](docs/screenshots/mobile-envelope.jpg) | ![Open invitation on a phone](docs/screenshots/mobile-invitation.jpg) | ![RSVP form on a phone](docs/screenshots/mobile-rsvp.jpg) |

The couple's panel:

![Guest list in the couple's panel](docs/screenshots/panel.jpg)

## Run it locally

Requires Go 1.27 or newer.

```sh
go run . -demo
```

This fills an empty `data/wedding.db` with fictional families and prints a demo login and the invitation links. Open <http://localhost:8080/admin>.

Run the tests with `go test ./...`.

## How it works

| Path | What it is |
| --- | --- |
| `/i/{token}` | The invitation of a whole family or of a single guest, who also sees their name and the couple's message. The token is 256 random bits. |
| `/admin` | Guest list, buffet list and settings (login required). |
| `/admin/password` | Creates or resets the couple's password using the `SETUP_CODE`. |
| `/music/{file}`, `/photo/{file}` | Background music and photo sent by the couple, kept in the data folder. |
| `/healthz` | Health check. |

| File | Contents |
| --- | --- |
| `main.go`, `config.go` | Startup and environment variables |
| `server.go` | Routes, middleware, static files |
| `invitation.go`, `admin.go` | Handlers |
| `music.go`, `photo.go` | Uploads. The browser shrinks the photo and the server converts it to WebP, without its metadata |
| `verses.go` | Bible verses shown along the invitation |
| `store.go` | SQLite schema and queries |
| `security.go` | Passwords, rate limits, headers, Turnstile |
| `web/` | Templates, CSS, JavaScript, fonts and images, all embedded in the binary |

The opening animation in `web/static/invitation.js` is a direct port of the approved design, so its numbers should stay as they are.

## Configuration

| Variable | Purpose |
| --- | --- |
| `BASE_URL` | Public origin, such as `https://example.com`. An `https` value turns on secure cookies and HSTS. |
| `SETUP_CODE` | Secret, at least 16 characters. Whoever has it can set the panel password. Leave it out to turn that page off. |
| `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY` | Cloudflare Turnstile keys. The site key is public and lives in `fly.toml`. Without the secret, only rate limiting protects the forms. |
| `CLIENT_IP_HEADER` | Header with the visitor's IP. Set it only when a trusted proxy always overwrites it. |
| `DATA_DIR` | Folder of the database, the music and the photo. Default: `data`. |
| `PORT` | Default: `8080`. |

## Deploy to Fly.io

`fly.toml` uses one 256 MB machine in Virginia (`iad`), with a 1 GB volume and daily snapshots kept for 14 days. It never sleeps while on, so there is no cold start.

1. If the name `casamento-isabela-felipe` is taken, change `app` and `BASE_URL` in `fly.toml`.
2. Create the app: `fly apps create casamento-isabela-felipe`.
3. In Cloudflare, create a Turnstile widget (Managed mode) for the site's hostname and put its site key in `fly.toml`.
4. Set the secrets. `openssl rand -base64 24` makes a good setup code; keep it somewhere safe.

   ```sh
   fly secrets set SETUP_CODE=... TURNSTILE_SECRET_KEY=...
   ```

5. Deploy: `fly deploy --ha=false`. The volume is created on the first deploy.
6. Open `/admin/password`, enter the setup code and choose the password.

Keep exactly one machine. SQLite lives on that machine's volume, so a second machine would have a separate database.

### Automatic deploys

Every push to `main` deploys after the tests pass, once the repository has:

- a secret `FLY_API_TOKEN`, created with `fly tokens create deploy`
- a variable `FLY_DEPLOY` set to `true`

### Turning the site off and on

Stop or start the machine on its page in the Fly.io dashboard, or with `fly machine stop <machine-id>` and `fly machine start <machine-id>`. The volume keeps all data. With `auto_start_machines = false`, a visit does not start a stopped machine. Before sending the invitations, set it to `true` with `min_machines_running = 1` and deploy.

### Restoring a backup

```sh
fly volumes list
fly volumes snapshots list <volume-id>
fly volumes create data --snapshot-id <snapshot-id> --region iad
```

Then attach the new volume to the machine by redeploying.

## Security

- **Access control:** each family can only read and change its own guests, and a guest's own link only that guest. Panel routes require a session that expires in 7 days and can be revoked.
- **Injection and XSS:** parameterised SQL, `html/template` escaping, and a Content Security Policy that forbids inline scripts.
- **CSRF:** cross-origin posts are rejected, and cookies are `Secure`, `HttpOnly` and `SameSite=Lax`.
- **Passwords:** argon2id. Session tokens are stored only as hashes.
- **Spam and brute force:** Turnstile on every public form, plus rate limits per IP and per account. Forms are refused if Turnstile cannot be reached.
- **Privacy:** invitation tokens never appear in logs or in the `Referer` header, and search engines are told not to index the site.
- **Dependencies:** CI runs `govulncheck` on every push and weekly, and Dependabot proposes updates.

Fonts are EB Garamond and Pinyon Script, both under the SIL Open Font License (see `web/static/fonts`).
