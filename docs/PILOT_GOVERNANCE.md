# Internal pilot governance and identity readiness

Status: proposed launch policy, not a statement of production capability. This complements `PRD.md`, `SECURITY.md` and `OPERATIONS.md`. The pilot sponsor, privacy owner, engineering owner and operations owner must approve it before onboarding real employees.

## Pilot charter

- Run a four-week, opt-in pilot with 20–30 consenting volunteers, one sponsor and 10–15 independently resolvable questions. Do not make participation, number of trades, or individual accuracy an employment performance measure.
- Start with delivery milestones, service-level outcomes and aggregate operational questions. Exclude individual hiring, layoffs, promotion, discipline, compensation, health, protected attributes, personal lives, confidential customer information and allegations. The forecast is a decision aid, not a replacement for ownership or a personnel decision.
- Points are non-transferable, cannot be purchased, withdrawn, redeemed or exchanged, and have no financial value. No compensation or prize is tied to points/returns. If applicable, obtain internal legal/HR approval before adding any incentive.
- Every question names an owner and an eligible resolver, a fixed measurement source, a horizon, a close timestamp, a resolution timestamp and an explicit ambiguity/cancellation rule. Exclude questions for which authorized participants do not have sufficient evidence or where a participant controls the outcome.
- Sponsor owns content approval, moderation and pause/stop authority. Provide a visible explanation of participation, information sharing, moderation, retention and where to raise concerns. Remove inappropriate content through a documented review, preserving minimal restricted audit evidence if necessary.

## Server-enforced role and privacy policy

| Capability | Participant | Assigned resolver | Operational admin |
| --- | --- | --- | --- |
| View allowed questions and aggregated forecasts | Yes | Yes | Yes |
| See own forecast, trade and balance history | Own only | Own only | Own only by default |
| Create a question or market | Eligible group, approved topic | Same as participant | Same as participant |
| Resolve with approved evidence | No | Assigned question only | Only with documented reassignment or dispute authority |
| Dispute eligible outcomes | Yes | Yes, subject to conflict policy | Yes, with independent reviewer for own dispute |
| Review disputes | No | No | Assigned restricted workflow |
| Manage identity, permissions or audit | No | No | Separate named operator role, not implied by dispute admin |
| Export individual histories | No | No | Restricted exceptional process; no bulk export for pilot analytics |

Resolvers should not have a financial or employment incentive to influence an outcome. For the pilot, disallow creator and resolver trades on their own assigned questions/markets as an explicit policy, with server-side enforcement required before activating it. Reassignment is a recorded event and cannot be used to evade conflict rules. Application permissions must be checked at the server for both /api and root routes, and for real-time subscriptions; hiding a control in the frontend is not authorization.

Public within the authorized cohort: question, category, definitions, deadlines, aggregate probabilities and counts, assigned resolver identity, non-sensitive outcome evidence and dispute status. Private: user's historical positions, exact forecast and trade history, account/balance data, authentication details. Resolver search should return only minimum display data needed to select an eligible person; do not expose an employee directory, email or privilege flags without a documented need. Program risk views must respect participating program permissions and suppress small cohorts (initial proposed threshold: five forecasters) to reduce inference about individuals. No named trade tape, individual public leaderboard or named reporting to managers.

Review evidence for secrets, financial/customer data or personal data before attaching it. Use links to approved internal sources; recipients still require the source's permissions. Don't automatically fetch arbitrary URLs or embed source content. Provide a moderator escalation/incident process when sensitive data appears.

## Identity transition plan (P0 before production pilot)

Current code supports local email/password accounts, session JWTs, token cookies, authenticated WebSocket handshakes and admin checks. This is useful for local development but is not a complete employee identity lifecycle. A production pilot is gated on the following design and verified behavior:

1. Adopt the organization's supported OIDC provider through authorization-code flow with PKCE and vetted provider library; validate issuer, audience, signature, expiry, nonce and state. Use stable provider subject plus issuer as identity, not email as immutable account key. Require approved employee group and explicit invitation/cohort enrollment. Do not let an arbitrary verified email automatically enter the pilot.
2. Keep local credentials only in explicit development mode. Production configuration must reject unconfigured identity settings rather than fall back to public registration. Map legacy accounts through an approved migration/reconciliation process; do not merge them on matching email alone.
3. Keep browser sessions in Secure, HttpOnly cookies over TLS and avoid URL or local-storage session credentials. Migrate browser client and WebSocket transport together, with server-side CSRF/origin protections. Maintain a documented CLI/service authentication contract separately if one is needed. Do not include tokens in logs or responses to analytics.
4. Authorize requests against current account status and roles, rather than depending on a role claim until token expiry. A small pilot can use an active-account/role lookup; design a revocable session record with bounded expiration, rotation and logout. Revalidate active subscriptions on role revocation or account disable; close them within the same agreed deadline.
5. Define a default-deny offboarding flow: identity-provider disable/group removal or operator decision revokes all sessions and access within five minutes, terminates real-time subscriptions, and removes access to restricted channels. Keep prior ledger outcomes balanced and historical resolution attributable through restricted identifiers. Reassign open resolver responsibilities to an eligible owner, record the reason, and notify the sponsor. Never delete historical transactions ad hoc to accomplish offboarding.
6. Production bootstrap grants, reassignments or admin revocations are named, approved actions, recorded in the audit trail. Local bootstrap is disabled once initial production roles are established. No shared admin account or unattended privilege grant.

Implementation dependencies: identity-provider selection/configuration; database migration for identity mapping, status, scoped memberships and sessions; coordinated frontend authentication change; server wiring in `cmd/server`; WebSocket lifecycle; tests of current roles and account status. This document does not implement those dependencies or claim they are satisfied.

## Audit trail requirements

Introduce a restricted append-only audit record, separate from application debug logs and the immutable market/trade ledger. Proposed event fields: event ID, UTC occurrence timestamp from server, actor internal UUID or system identity, actor role/scope at time of decision, action, object type/ID, outcome, reason code, correlation ID, and minimal safe before/after state where justified. Mutating business actions and their audit event must commit together; a rollback must not imply success. Background processing must log a system actor and stable operation identifier. Protect audit access with separate audited permissions and avoid allowing ordinary UI to edit or delete the trail.

Events: identity enrollment, disable/re-enable, role grant/revoke, session revocation, moderator approval/rejection, creation and reassignment, outcome resolution/cancellation, dispute submission/review, reconciliation/settlement completion and failure, as well as exceptional export/access. Authentication failure metrics belong in rate-limited operational logs without sensitive inputs. Minimize event payloads; never copy passwords, session tokens, refresh credentials, raw headers, full request bodies, personal forecast rationales or confidential evidence into audit. Audit reads/exports themselves require a business purpose, named approval and logged access.

Suggested pilot retention (provisional, subject to organizational privacy/security approval): raw operational logs 30 days, restricted audit events 90 days, personal forecast/trade data through pilot evaluation plus 30 days, genuinely aggregate de-identified results as approved. Backups inherit the deletion schedule; legal holds override deletion only by approved process. Record actual retention, storage locations and deletion procedure before launch. Do not promise deletion if ledger integrity or documented legal retention requires preserving limited records.

## Pilot evaluation

Pre-register metrics before opening pilot:
- Forecast accuracy: fixed horizon (for example, seven days before resolution), compare anonymized aggregate Brier score against a separately captured baseline on matching resolved questions. Only include outcomes with reliable evidence; report cancelled/ambiguous cases separately. For binary forecasts, score is mean `(p - y)^2`, lower better. For multi-option forecasts, agree on categorical scoring separately; do not combine incompatible metrics. Report sample size and uncertainty, not guaranteed improvements.
- Engagement: percentage of opted-in volunteers who participate voluntarily, questions with enough independent forecasters and qualitative ease of participation. Count unique participants, not transactions or volume. No named rankings.
- Decision benefit: sponsor records whether a forecast changed a decision, risk mitigation or escalation, and lead time before outcome. Include examples without exposing participant identities.
- Trust/reliability: zero unauthorized role changes, zero duplicate payout credits, no unresolved access-revocation checks, all resolved questions supported by approved evidence, and incidents tracked through closure.

A decision to expand requires pilot sponsor approval after review of adoption, calibration, privacy incidents, operational load and observed decision value. Low participation or inconclusive scores are results, not reasons to pressure employees.

## Release gates and evidence

| Gate | Evidence required | Accountable owner |
| --- | --- | --- |
| Cohort / content | Signed charter; reviewed questions and resolvers; no restricted categories | Sponsor |
| Identity / permissions | Approved provider; tested enrollment, current-role enforcement, disable, logout, and denied access | Engineering / IT |
| Private data | Reviewed API/WS response fields; no unauthorized directory/forecast export; aggregate threshold applied | Privacy owner |
| Audit integrity | Audit action coverage, access review, and successful end-to-end correlation for representative permitted workflows | Engineering / operations |
| Business integrity | Test report for create, trade, close, resolve, dispute, idempotent payout; recovery rehearsal | Engineering / operations |
| Support | Named moderator and incident owner; stop/pause and communication plan; backup retention | Operations |
| Evaluation | Baseline, time horizon, cohort privacy and scoring definition recorded without relying on individual rankings | Sponsor |

These gates are not checked off until verified in staging with synthetic or approved pilot data. Do not deploy, enroll employees, configure real SSO credentials, or publish actual personal or corporate information solely on the basis of this document.
