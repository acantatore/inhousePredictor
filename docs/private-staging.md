# Private synthetic staging bundle

This is a gated demonstration build, not a production deployment or permission to run a live company pilot. The normal Dockerfile and Vite development workflow remain available.

## Runtime setup (operator only)

Build the repository's `Dockerfile.staging` as one application service. It combines the React/Vite production output with Go, serves SPA navigation and deep links at the root, and reserves `/api` for the API and WebSocket. The service listens on its runtime `PORT` (default 8080). PostgreSQL must be a separate private, empty database; do not import organizational data. Keep the provider's public domain/networking disabled until separately authorized by the owner and the gate has been verified.

The staging image sets `SPA_DIST_DIR=/app/frontend` at build time. Supply all of the following at runtime through approved secret/settings storage, **never** through the repository or frontend build arguments:

| Setting | Purpose |
|---|---|
| `STAGING_DEMO=synthetic-private` | Required opt-in to this restricted demo mode. |
| `STAGING_GATE_USER` | Operator-chosen outer Basic Auth username. No default. |
| `STAGING_GATE_SECRET` | Independently generated random secret of at least 32 bytes, distinct from the app JWT key. |
| `JWT_SECRET` | Independently generated random application signing key of at least 32 bytes. |
| `DATABASE_URL` | Private isolated synthetic-only PostgreSQL connection. |
| `ALLOWED_ORIGINS` | Exact authorized HTTPS origin for WebSocket after an HTTPS endpoint is explicitly approved; never wildcard. |
| `PORT` | Runtime platform port. |

The dedicated staging binary includes an immutable build marker and refuses to start when the runtime staging marker, bundle, or distinct credentials are absent, including when both runtime staging markers are unset. The gate covers every path, including the SPA assets, API, registration and WebSocket; it is not a replacement for the application's own authentication. There is no unauthenticated HTTP health page in this restricted mode. Do not disable the gate to satisfy a provider health check.

## Access

Only permit HTTPS at the user-facing ingress. Keep plain HTTP inaccessible to browsers; any Railway-internal HTTP hop is confined to the private network after trusted TLS termination. Do not expose an HTTP endpoint or submit gate credentials over HTTP. Once an owner-authorized HTTPS endpoint has been configured, the first navigation presents the browser's HTTP Basic Auth prompt. Enter the operator-provided gate credentials, not your app account. A separate short-lived (8 hours), HttpOnly, Secure, host-only cookie keeps the outer gate authenticated while the app continues using its own token. The staging frontend uses the same-origin app cookie for its WebSocket, without placing the app token in the URL. The normal local development WS behavior is unchanged. App logout clears the frontend token but does not currently clear or revoke the inner app authentication cookie, and it does not revoke the outer staging gate. Restrict this demo to one trusted operator using a dedicated private browser profile; do not share a browser or workstation session. Close the complete private browser session after use. Rotate the outer gate secret when revoking access; real inner session invalidation remains a mandatory production gate.

Create only fictional profiles with emails ending in `.invalid` after passing the gate, and invent all market questions, evidence, and program names. The UI displays the synthetic staging warning. The gate and fictional-email rule cannot verify that free-form text is synthetic, so do not enter real employee, customer, business or financial data. Never reuse an actual work password. Do not enable sign-up for the public.

## Cost and availability boundaries

This change does not create a Railway service, database, public domain, billing commitment, persistent volume, or external job. The operator must independently verify that the selected Railway Free plan can host the app and database within available quotas, without an upgrade or paid add-ons. Do not assume a free plan supports always-on service or production SLAs; use one demo instance, monitor quota, and stop/delete disposable resources only when the owner authorizes the action.

Settlement polls at startup and normally every minute while the app is running. The forecast background worker also requires a running process. If a free service sleeps, stops, or exhausts quota, scheduled work may be delayed until it runs again. Do not add paid keep-alive or external polling to defeat plan limits. Do not claim guaranteed settlement times from this demo.

## Verification and pilot gate

CI builds and tests the actual staging image using local disposable PostgreSQL and generated fixture credentials. It verifies that the dedicated staging image refuses to start without its runtime private staging settings, that the outer gate denies normal unauthenticated requests, the browser entry and assets/deep links are served after gate authentication, the app's own authentication remains independent, synthetic registration and app login work, and the normal cookie-authenticated WebSocket handshake succeeds. The CI loopback HTTP test explicitly supplies Secure cookies; deployed browsers must use HTTPS. After a separately authorized endpoint is created, independently rehearse the browser login and ensure the service and database are not otherwise publicly reachable.

The demo is not ready for actual company use: SSO, account lifecycle/offboarding, authorization boundaries, privacy and audit enforcement, shadow-market economics/reconciliation, real browser E2E and actual staging recovery requirements remain launch gates. Do not treat a green build as their sign-off.
