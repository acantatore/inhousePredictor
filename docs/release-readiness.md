# Release readiness and staging checklist

This checklist applies to the play-money internal pilot. A green CI run is necessary but not sufficient to launch.

## Automatic gates

The `test` GitHub Actions workflow runs when a pull request is opened, synchronized or reopened, on pushes to `main`, and by manual dispatch. It runs:

- Go dependency integrity, all Go tests (including Testcontainers tests), vet and build.
- Frontend locked install (`npm ci`), tests when configured, and TypeScript/Vite production build. Until the frontend test command exists and executes successfully, frontend unit-test coverage is a separate release requirement.
- A disposable PostgreSQL 16 and freshly built API image using `scripts/compose.ci.yml`. Unlike local Compose, the database receives no init SQL through a host mount; the API must initialize its schema from the runtime image. The smoke test registers two synthetic accounts, signs in, checks identity, creates and retrieves one market, then makes a logical backup and restores it to a separate database. The restored database must contain the two accounts and market. CI cleans up its dedicated stack and backup even when a check fails.

Run the same gates locally:

```bash
go mod verify
go test -count=1 ./...
go vet ./...
go build ./...
cd frontend
npm ci
npm run test --if-present
npm run build
```

Only on a disposable Linux test runner with Docker, Bash, GNU date, curl, jq and openssl, run `CI=true bash scripts/ci-smoke.sh` from the repository root. Port 8080 must be available; never run the smoke on a shared or production host. It uses generated credentials and synthetic fixtures, not organizational data.

## Pilot staging gate (manual until full browser automation exists)

1. Create a separate staging environment and database with throwaway records and limited access. Select a versioned API image and frontend bundle from the same reviewed commit. Configure secrets through the organization's approved secret manager; never commit them. Use TLS and an explicit production-like origin allowlist. Disable public registration for a restricted pilot if that access policy has not yet been implemented.
2. Verify fresh database startup and startup with a sanitized prior schema. Record the commit, migration outputs, and timestamp. Verify permissions and account lifecycle with authorized synthetic test users.
3. Open the staged frontend in the target browsers. Verify registration/login (if enabled), browse and create market, trade a non-self-created market, portfolio, sell, resolution by assigned resolver, dispute, admin review, and payout reconciliation. Use synthetic markets and points. Verify loading/empty/error states, responsiveness, live updates and accessible navigation. Record expected and observed results. This browser-level path is not yet automated by the API smoke.
4. Verify that operational logs contain request outcomes and errors without plaintext passwords or tokens, and alerts reach the agreed pilot operator. Record observed availability, error rate, and a recovery owner. Stop the rollout when a money-like invariant, authorization or migration check fails.

## Backup and recovery

The CI restore rehearses PostgreSQL tooling and schema round-trip on fixtures only. It does not demonstrate a production backup strategy or actual recovery time.

Before first real users, decide recovery point and recovery time objectives; provision periodic encrypted backups with access control and retention; run a staging restore from an approved backup into an isolated destination. Confirm the backup's schema and application version, row counts, market/portfolio/ledger consistency, and reconciliation against the recorded reference. Capture elapsed restore and application startup times, owner and date. Delete temporary copies under the approved data retention rules.

For an application rollback, retain the previous reviewed image and frontend bundle. Confirm whether the older application is compatible with the current schema before deploying it; never assume a destructive schema downgrade is safe. If incompatible, follow the reviewed restore/forward-fix plan and obtain the data owner's approval before restoring over real user data. Rehearse this decision path in staging, not production. Resume writes only after the designated operator confirms integrity.

## Release decision

A reviewer must see green backend, frontend and smoke checks, and signed-off pilot staging and recovery rehearsal. Do not merge or deploy a failed, untested or unreviewed release. CI does not provision infrastructure or deploy anything.
