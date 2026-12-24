# SunAPI Open Source Edition

SunAPI Open Source Edition contains only the source trees intended for public
release:

- `front/` - the web console.
- `backend/` - the local proxy server.

Experimental, clean-room, cache, build, and packaging workspaces are intentionally
not included in this tree.

All UI source, icons, charts, animations, and public assets that belong to the
release are kept inside `front/`. Experimental assets from `front-new/` are not
part of this open source edition.

## License Summary

This repository is a license-aware aggregate. Different subdirectories may be
covered by different licenses:

- `backend/` is licensed under the MIT License. See `backend/LICENSE`.
- `front/` includes code derived from the new-api frontend and is distributed
  under the GNU Affero General Public License v3.0 or later where those file
  headers apply. See `front/LICENSE`.
- `front/src/features/playground/` contains the SunAPI Creator Studio
  Components and is licensed under the SunAPI Creator Studio Source-Available
  Commercial License v1.0. See `LICENSE-CREATOR-STUDIO`. This part is
  source-available proprietary code; modification, redistribution, hosting,
  sale, resale, sublicensing, and commercial use require prior written
  permission from the SunAPI project owner.
- Files with explicit license headers keep those headers and terms.
- The root `LICENSE` file is a license map, not a single-license override.

When running a modified network service based on AGPL-covered frontend code,
you must provide the complete corresponding source code to users who interact
with the service over a network.

## Upstream Attribution

The frontend contains AGPL-covered work by QuantumNous/new-api contributors.
Preserve the visible attribution required by upstream notices:

> Frontend design and development by New API contributors.

Also preserve a prominent link to the original project:

https://github.com/QuantumNous/new-api

See `NOTICE` and `OPEN_SOURCE_COMPLIANCE.md`.

## Development

### Frontend

```powershell
cd front
npm install
npm run dev
npm run build
```

The open source copy is prepared as a standalone tree. Workspace-only dependency
specifiers are replaced with explicit versions in `front/package.json`.

### Backend

The packaging scripts build and embed the console. For a manual build, copy the current frontend output before compiling the server.

```bash
mkdir -p backend/internal/sunstatic/dist
cp -a front/dist/. backend/internal/sunstatic/dist/
cd backend
go build ./cmd/sunapi
```

### macOS App

```powershell
./scripts/package-macos.sh
```

The macOS app uses a native launcher stub plus `scripts/macos/SunAPI.launcher`.
It opens a dedicated SunAPI Terminal console, prints `sunapi-server` logs there,
and stops the server when that console is closed. Launcher diagnostics are
written to `~/Library/Logs/SunAPI/launcher.log`.

## Linux deployment

See [LINUX_DEPLOYMENT.md](LINUX_DEPLOYMENT.md) for Docker Compose and Linux binary deployment instructions.

Fresh SunAPI data directories use port `18317` by default, including the Windows local build. Existing installations keep their saved port. To move an existing local installation from `8317`, change **Settings → Service → Port** to `18317` and restart SunAPI.

## Security

Do not treat source availability as a security weakness. Security controls should
be implemented through authentication, authorization, rate limiting, secret
handling, signed releases, and secure defaults.

Report vulnerabilities according to `SECURITY.md`.

## Brand

SunAPI names, logos, and release channels are project brand assets. Open source
license grants apply to code, not to permission to impersonate official SunAPI
releases or services. See `TRADEMARKS.md`.
