// Command factory-gate owns the Factory's Google sign-in, passkeys and opaque sessions, apart from the admin dashboard:
// it reads none of the dashboard's cookies, keys, Google client or staff data.
// The gate has its own RP ID and passkey store. Admins can open recovery for other users, not themselves. After the signup deadline, a first passkey needs an admin.
//
// It runs as a Lambda (provided.al2023, arm64: GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -o bootstrap .)
// behind a RESPONSE_STREAM function URL. Set FACTORY_GATE_URL on factory-ui to that HTTPS origin. Its server forwards
// /api/gate/** with X-Vercel-OIDC-Token (the request's Vercel OIDC token, falling back to VERCEL_OIDC_TOKEN).
// The gate trusts X-Real-IP and X-Vercel-IP-* only with a valid token; X-Forwarded-For is ignored. __Host-factory-session is the only browser
// cookie sent to the gate; during the Google redirect it holds an opaque flow handle, not a session token.
// Settings: GATE_ENV, GATE_ORIGIN (its host is the WebAuthn RP ID), GATE_EXTRA_ORIGINS,
// GATE_GOOGLE_CLIENT_ID, GATE_TABLE, GATE_GOOGLE_SECRET_PARAM (an SSM SecureString name read at startup),
// GATE_ADMINS (a role for active staff, never admission), GATE_PASSKEY_DEADLINE (RFC3339).
// Set GATE_RP_BASE_DOMAIN to your dedicated Factory hostname (default factory.example.com). The gate's origin must be
// at or below that hostname; additional origins must be at or below the configured origin's host.
// Set GATE_VERCEL_TEAM (team slug), GATE_VERCEL_PROJECT (project name), and GATE_VERCEL_ENVIRONMENT (a preview or custom environment, e.g. staging, for staging;
// production for production). Optional GATE_VERCEL_TEAM_ID and GATE_VERCEL_PROJECT_ID pin owner_id and project_id:
// once set, the token must carry that claim with that value. The gate validates RS256 using the team issuer's cached JWKS and requires the exact team
// issuer, audience and project/environment subject. It rejects expired tokens and allows 30 seconds of skew for iat.
// The first admins' staff items are seeded before traffic (pk "staff", sk the email; see store.go).
// .github/workflows/factory-gate.yml packages the Lambda for deployment to infrastructure you manage.
//
// GATE_APPROVAL_KEY identifies the Ed25519 KMS signing key. GATE_FRONTDESK_URL is the required upstream HTTPS origin,
// with an optional proxy path prefix such as /frontdesk;
// GATE_FRONTDESK_EXE_TOKEN_PARAM optionally names the exe.dev bearer token's SSM SecureString.
// Set GATE_APPROVER_EMAIL and GATE_APPROVER_LOGIN together to authorize signed approvals. The login must match the
// upstream approver identity. Without these settings, passkey-card approvals and disabling crosstalk are denied.
// Optional GATE_POST_PUSH_TOPIC names the upstream notification topic; unset disables phone registration.
// Only GET on the exact /api/gate/public-key path needs no Vercel OIDC token; it returns JSON with id (the last 12 characters of the KMS key ID) and public_key (standard base64 DER SPKI).
// GET /api/gate/link-preview/{id} still requires the Vercel OIDC token but not a session.
// Staging only: GATE_TEST_MINT_KEY_PARAM optionally names a dedicated SSM SecureString read at startup.
// With it set, GET /api/gate/test-signin?t=<token> requires Vercel OIDC and a one-time HMAC token for active staff
// configured by GATE_TEST_SIGNIN_EMAIL (default factory-test@example.com). Use the same address in production to block
// Google sign-in for it there. The token is base64url(JSON) + "." + base64url(HMAC-SHA256(key, JSON)); the JSON has
// email, env ("staging"), exp (Unix seconds, at most 120 seconds ahead) and nonce. Nonces use the table's expires TTL.
// A successful sign-in is audited and redirects to /auth/passkey with a pending test session, subject to the same
// passkey rules as Google sign-in. POST /api/gate/v1/test-signin consumes the same token and returns a two-hour test
// key without a passkey; previews cannot use it. Set device to app (the default), phone, or mac. An app sends name
// and access (read or act), with no answer_key. A phone requires a valid answer_key and defaults its name to iPhone;
// a Mac may omit its answer_key and defaults its name to Mac. Neither sends access. An answer_key is an unpadded
// base64url uncompressed P-256 public key. The response contains key and email, plus expires for phone and Mac.
// Production ignores the parameter and has neither test sign-in route.
// Staging only, with the mint key: GATE_PREVIEW_TEST_SIGNIN=on lets factory-ui branch previews (Vercel preview environment of the
// configured project, origin <project>-git-<branch>-<team>.vercel.app) use that link without the passkey step, for the test account only
// on the exact, comma-separated HTTPS origins in GATE_PREVIEW_ORIGINS
// (preview.go); such a session works on previews alone and serves only the session check, sign-out and the Front desk forward.
// For test devices on these previews only, POST /api/gate/test-pair starts and polls a nonce sign-in (testpair.go).
// A one-time test link with env "staging-pair" approves the nonce; the device then gets the factory-test preview session.
// frontdesk-service gate-test-mint prints the one-time staging URL. Set FRONTDESK_GATE_TEST_MINT_KEY_FILE to a 0600 file
// with exactly the SecureString bytes (no extra newline). Treat the URL as a secret; never echo or log it.
// Pin public_key as one line in FRONTDESK_GATE_PUBLIC_KEY_FILE and set FRONTDESK_GATE_ENV to the matching GATE_ENV.
// FRONTDESK_GATE_STAGING_PUBLIC_KEY_FILE can pin a distinct staging key alongside production or on its own.
// Front desk verifies each envelope only with its claimed environment's pin. Staging accepts test sessions only;
// signed link previews are production-only.
// Front desk refuses /factory/ requests without a pin.
//
// go run . -listen 127.0.0.1:8080 with GATE_GOOGLE_CLIENT_ID and GATE_LOCAL_GOOGLE_SECRET runs it on an in-memory store with an
// ephemeral signing key.
// Add -state <dir> to keep the store and signing key in that directory instead (localstate.go), so a restart keeps every
// passkey and Front desk's pinned key; the directory and its files must be private to the gate's user, and one gate holds it at a time.
// -state also turns on one-time sign-in links (signinlink.go), and then Google is optional: on the gate's machine,
// factory-gate -state <dir> -mint-link <email> prints a link that signs that active staff member in once within 15 minutes,
// like a Google sign-in, so a passkey is still needed. Without Google, GET /signin/google sends people to the page that
// explains this.
// With -listen only, GATE_ENV defaults to production. Without Vercel settings or previews, the gate accepts requests
// without an OIDC token and ignores their location headers. GATE_LOCAL_OIDC=off also does this with Vercel settings present
// when previews are disabled. Keep the standalone listener private.
// Local mode allows HTTP for GATE_FRONTDESK_URL or leaving it unset to disable forwarding.
//
// Sign-in is one passkey touch (signin.go): POST /passkey/signin/begin (no session) returns a flow handle and the options
// of a discoverable, user-verified passkey request; POST /passkey/signin/finish ({"flow","credential"}, from the same
// address and origin, within five minutes, once) finds the active staff member holding that passkey and sets a
// passkey-verified session, or, with "device" ("phone" with "answer_key", or "mac" with an optional one) and "name",
// returns a device key. With "device":"app", a nonblank "name" and "access" ("read" or "act"),
// it returns a v1 app key instead. New passkeys must be discoverable. Google sign-in stays for adding a
// first passkey and for recovery.
//
// Routes, all under /api/gate, every POST with an allowed Origin: GET /signin/google and /callback/google; GET /session
// (state, has_passkey, can_register and enrolment_closed drive the sign-in screens);
// POST /passkey/{login,register}/{begin,finish}; GET /sessions, POST /sessions/end, POST /signout; admin only, with a
// passkey touch under five minutes old: GET /admin/staff, POST /admin/staff/{add,remove}, POST /admin/enrolment/open
// ({"email","lost"}: a 15-minute first-passkey window; lost also revokes the passkeys and sessions),
// POST /admin/passkeys/short ({"email","credential_id","short"}: the WebAuthn base64url credential ID and a boolean),
// GET /admin/audit, and GET /admin/sessions. Admins can set or clear the short mark on their own or another active staff member's passkey;
// the change is audited and does not change previously verified sessions.
// Google sessions pending their first passkey touch expire seven days after sign-in. The first successful passkey
// login fixes the lifetime at 12 hours for a marked passkey or seven days otherwise, measured from sign-in.
// Staging test sign-in sessions have a fixed two-hour lifetime from sign-in, even after passkey verification.
// Later touches never reset that expiry. GET /sessions shows the lifetime in seconds as lifetime_seconds.
// Session lists include last_used, a best-effort timestamp refreshed when a request loads a valid session, at most
// once per five minutes per session. GET /admin/sessions groups live sessions by active staff email, sorted by email,
// reading at most 200 staff rows and 50 session rows per active staff member before filtering. Session IDs are digests,
// not cookies. The list is read-only and unaudited; only owners can end individual sessions.
// ANY /fd/{path...} requires a passkey-verified session and an allowed Origin for unsafe methods, and forwards signed
// requests to Front desk's /factory/{path...}. GET /fd/whoami returns the verified identity, including whether an
// approval statement is present, not the statement itself. For POST /fd/approvals/{ts}/answer, the gate looks up the
// card and adds a signed approval claim for passkey cards. Those answers and POST /fd/crosstalk/off require the configured approver
// and a passkey touch at most five minutes old. GET /sessions includes the last sign-in address and place
// from Vercel, refreshed on passkey login.
//
// Device keys (devices.go) let a Mac's Factory helper or the Post iPhone app read what waits on its owner. The app
// sends the key returned at passkey sign-in as the session cookie.
// A device key is a session of kind "device": never bound to an address, it lapses 30 days after its last use (a staging
// test key two hours after issuance), lists and ends with its owner's sessions and ends with the account generation. Every
// gate route that reads a session refuses it except GET /fd/approvals, /fd/notifications and /fd/whoami (and, for a Mac's key, /fd/helper/latest and
// /fd/helper/download) without a query, and the envelope it
// forwards carries "device": true, which Front desk checks against the same list.
//
// Client API v1: POST /v1/signin/{begin,finish} are the app-only passkey sign-in routes (both take "device":"app").
// POST /v1/test-signin issues test app keys on staging only, as above. The gate authenticates app bearer keys and forwards
// their access to Front desk. POST /v1/passkey/{begin,finish} refreshes an act key's passkey touch for card approvals without
// changing the key's lifetime.
// See jobs/frontdesk-service/client-api-v1.yaml for the API.
//
// Phone keys (phone.go) are device keys for the Post iPhone app. At sign-in it sends "answer_key", the public half of
// a Secure Enclave key that iOS uses only after Face ID. A phone key may also POST the voice-call paths, and POST
// /fd/approvals/<card>/answer (approve, choose or changes) only with an X-Factory-Answer
// header: that key's signature over the card, the exact body, a time within a minute and a nonce used once. Its envelope
// carries "phone": true and "device_name"; Front desk lets it answer only cards voice may answer and names the phone on
// the ledger line.
package main
