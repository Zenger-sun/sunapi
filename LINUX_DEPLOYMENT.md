# SunAPI on Linux

The repository overview remains in [README.md](README.md).

The Linux deployment runs the `sunapi` server, embeds the built React console, and stores its database, generated configuration, and OAuth credentials under `/data`.

## Docker Compose

Install Docker Engine and the Compose plugin. From this directory, create a random setup token and start the service.

```sh
umask 077
printf 'SUNAPI_SETUP_TOKEN=%s\n' "$(openssl rand -hex 32)" > .env
docker compose -f docker-compose.sunapi.yml up -d --build
```

Docker Compose binds SunAPI to `127.0.0.1:8317` and starts Nginx on host port `80`. Nginx forwards `/api` and the console routes to SunAPI on port `8317`, and serves files under `/download/` from the host `/share` directory. Open TCP port `80` in the cloud security rules and host firewall. Keep port `8317` restricted to localhost. Visit `/setup` through Nginx for first-time admin setup and enter the `SUNAPI_SETUP_TOKEN` value from `.env`. Change the default admin password to a unique passphrase of at least 12 bytes. The token only protects first-time setup. Keep it configured until the admin has been initialized. It can then be removed from `.env`.

The named `sunapi-data` volume contains sensitive account tokens and the database. Back it up as a secret and restrict access to it. To apply updates, rebuild the image and keep this volume.

## Upgrading an existing deployment

SunAPI embeds [CLIProxyAPI v8.1.33](https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.33) at commit `eaa493953b0e41801e6db03d7deda2367e3f0bab` with local changes for channel routing, account selection and usage reporting.

Back up the existing data volume and keep the existing `.env`. Run `docker compose -f docker-compose.sunapi.yml up -d --build` from the same directory to reuse the volume. Avoid `down -v` because it removes the database and credentials.

For this upgrade, keep both SQLite and the managed auth files in the volume. CPA writes refreshed credentials to those files. The first start adds columns for model prices, member references and API key IDs. Existing usage is retained without charging keys again. Recreate the proxy with `docker compose -f docker-compose.sunapi.yml up -d --force-recreate nginx` to pick up the WebSocket headers in the mounted Nginx configuration.

Review the base URL on existing Codex channels. Leave it blank for CPA's default Codex endpoint. Only set a custom URL for a trusted server that should receive these credentials. SunAPI accepts HTTPS and loopback HTTP. A legacy channel with an invalid URL stays out of rotation until you correct it.

SunAPI has a single server entry point. The standalone CPA admin panel, management protocols and CLI are removed. The Responses API still supports WebSocket connections. The embedded SunAPI console serves `/`, `/login` and `/setup`.

## Build a Linux binary

Use Go 1.26.10 or later (the module selects Go 1.26.12) and Node.js 22 with npm. The script creates `build/sunapi_linux_amd64` by default.

```sh
bash scripts/build-linux.sh
```

Run the binary as a dedicated unprivileged Linux user. Keep `-data` on a private persistent filesystem. For network-accessible first-time setup, configure a long random `SUNAPI_SETUP_TOKEN`. Without that environment value, the initial setup route accepts loopback requests only.

```sh
SUNAPI_SETUP_TOKEN="$(openssl rand -hex 32)" ./build/sunapi_linux_amd64 -host 127.0.0.1 -port 8317 -data /var/lib/sunapi -no-browser
```

Expose the service through a TLS reverse proxy. Restrict access to the admin console and API according to your deployment needs.

## Codex account pools and Team seats

SunAPI's channel groups route eligible requests to accounts in that group. A Codex channel can contain one or several credentials, including credentials imported in batch mode. The server stores managed OAuth files in its auth directory with owner-only permissions and leaves externally managed credential files untouched.

Open **Channels → Manage Codex accounts** to add, disable, reauthorize or remove a member. Removing a member keeps its usage history. Reauthorization requires the same account and workspace. Add a replacement before removing the last member.

**Fetch models** in the channel editor returns the intersection of enabled members' catalogs. Review and save the selection. **Sync account models** limits one member to the models in both its catalog and the saved channel list. Unsynced members use the channel list. The playground shows a model when any enabled member is configured for it. Channel tests use the first matching member. Use the individual test button to verify each account. Tests send a small upstream request and can consume quota.

### Diagnosing a short model list

1. Open **Channels → Manage Codex accounts → Reauthorize → Manual authorization**. Choose the intended Business workspace on the official sign-in page if prompted.
2. Paste the full localhost callback URL and review the email, reported plan and workspace suffix. Confirm within ten minutes. If either email is missing or the addresses differ, use **Add account**.
3. For the same workspace, confirmation replaces only the credential. For a different workspace under the same email, **Add workspace** creates a separate disabled member. The existing account stays in place.
4. Enable the new member when ready. Use **Sync account models** to inspect its catalog and update its model limits. Disable the old member temporarily to see only the new catalog in **Fetch models**.

Use **Fetch models** before replacing the channel selection. Match the account number to **Manage Codex accounts**. The reported plan and last four characters of the workspace ID are hints from the credential. Only the upstream response determines what appears in the picker. The picker never substitutes the bundled CPA model list.

- With one enabled account there is no intersection. Compare the upstream count with the selectable count. Hidden entries, invalid IDs and duplicates are excluded. Compare the result with the Codex picker signed into the same workspace.
- With multiple enabled accounts, compare each selectable count with the shared count. Use per-member sync to inspect individual lists. A failed lookup does not silently remove a member from the calculation.
- On a 401, try refreshing the credential. If that fails, authorize again in the intended workspace. On a 403, check Codex access with the workspace administrator. To change workspaces, add a separate account and verify it before removing the old one.

CPA may try up to three eligible credentials for a retryable request. Per-member tests stay pinned. The dashboard and member dialog show locally recorded usage. In **Settings → Model price overrides**, enter input and output prices in USD per 1,000 tokens. Overrides take precedence over channel prices and the group multiplier still applies. A successful key request debits quota when its usage is recorded. Concurrent in-flight requests can exceed a remaining balance.

For ChatGPT Team seats, add or invite members in the official ChatGPT Team controls. Each member then authorizes their own account in the SunAPI console. Assign those channels to the same group to create the pool. SunAPI does not automate invitations or use undocumented Team administration endpoints. Account availability and usage remain subject to the account's plan and OpenAI service rules.

Ordinary user registration remains disabled. The current console has a single administrator and no per-user isolation for API credentials, usage, or account-pool access. Enabling public registration before adding tenant-scoped authorization would expose shared resources.

## Security review scope

This repository review is not a penetration test or a formal security audit. The Linux package uses an unprivileged container user, a private persistent volume, a loopback-only published port, a setup token, and restricted container capabilities. The application also protects remote first-time setup, rate-limits admin login attempts by direct peer address, uses strict same-site admin cookies, and writes managed Codex auth files with mode `0600`.

Keep the host and reverse proxy patched, use TLS, keep the setup token and persistent volume private, and avoid exposing admin endpoints directly to the public internet. See [sub2api](https://github.com/Wei-Shaw/sub2api) as a reference for account groups and OAuth credential management. Its broader tenant and account lifecycle features are not all present in SunAPI.
