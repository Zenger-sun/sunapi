# Release Process

## Prepare

1. Verify the open source tree contains only `front/`, `backend/`, and release
   metadata.
2. Run frontend checks.
3. Run backend tests.
4. Review `OPEN_SOURCE_COMPLIANCE.md`.
5. Review `LINUX_DEPLOYMENT.md` and the SunAPI deployment configuration.

## Build

Frontend:

```powershell
cd front
npm install
npm run build
```

Backend:

```bash
mkdir -p backend/internal/sunstatic/dist
cp -a front/dist/. backend/internal/sunstatic/dist/
cd backend
go build ./cmd/sunapi
```

macOS app and DMG:

```powershell
./scripts/package-macos.sh
```

## Publish

For each release artifact:

- publish the exact corresponding source archive
- include `NOTICE`, `OPEN_SOURCE_COMPLIANCE.md`, `SECURITY.md`, and
  `TRADEMARKS.md`
- include `LICENSE`, `front/LICENSE`, `backend/LICENSE`, and
  `THIRD-PARTY-LICENSES.md`
- include checksums
- sign artifacts when possible

For hosted services using AGPL-covered code:

- publish the corresponding source for the deployed version
- provide a visible source link in the UI
- preserve upstream attribution
