# SunAPI

## Verification

- Review the changed code and its callers before committing.
- By default, limit automated verification to necessary static type checks for the changed code.
- Skip tests, builds, linters, service startup and runtime checks unless the user explicitly requests them.
- When the user asks to skip checks, review the source only and do not run type checks either.
