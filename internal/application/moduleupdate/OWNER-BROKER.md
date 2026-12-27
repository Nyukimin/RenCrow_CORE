# Owner broker boundary (isolated, not installed)

This package extends the planned module-update controller with a narrow
owner-authentication boundary. Only canonical begin/recover plus operation,
module and release IDs are accepted. It does not add root privileges, a
daemon, a shell, arbitrary paths, an HTTP endpoint, a secret store, signing
identity, or an installed transport. There is no default allow policy.

An installed transport must inject one PeerVerifier scoped to the accepted
connection, not decode evidence from the request. On macOS an existing local
Unix connection can supply kernel peer audit token (LOCAL_PEERTOKEN) and
Security.framework can resolve SecCode using kSecGuestAttributeAudit and
validate a restrictive enrolled code requirement with SecCodeCheckValidity.
Equivalent XPC peer code signing enforcement may be evaluated. An
unprivileged toy negative test of the former mechanism is not proof of an
enrolled owner client. No owner-positive, Keychain, root daemon or real
credential is implemented here. Same UID/ordinary bearer/process name/PID
alone is not authority; require actual audited identity, verified exact
live signature and restricted runtime, with a server-generated accepted
connection identity. Policy must specifically map the approved UID/code and
operation/module/release to current protected policy revision and manifest
digest. No arbitrary release discovery. Revocation/policy updates must use
the existing monitor lock.

An independent owner-intent proof verifier must verify the complete
challenge, not treat ordinary same-UID app authorization as a privileged
credential. The toy tests use a synthetic HMAC only; real protected key
provisioning and anti-signing-oracle design are separate. Ordinary owner
application authentication remains needed at application ingress. A generic
CLI which any same-UID agent can invoke is not a protected client. Existing
monitor recovery is independent and stays enabled.

Challenge binds nonce, boot epoch, actual peer/connection hash, canonical
invocation, protected policy and manifest digests and 30-second expiry.
At most 64 outstanding challenges in memory; the actual transport also
needs bounded connections/rate limit and deadlines. Old epoch has no
authority; same-peer nonce consumed before proof validation, failed action
cannot reuse it. Verify actual peer/policy before committing the exact
request and again under the existing Controller lock before fetching
trusted manifest. The proof verifier receives a bounded context; every
trusted injected adapter must honor context deadlines. Immutable policy
mapping updates must share that lock to avoid a postcheck revocation race.

No second mutation journal is introduced. Existing Controller persists the
operation and exact step before any effect, and serializes against the root
monitor. A duplicate completed operation cannot execute twice. Unknown
result yields a restricted error: do not retry as new operation; inspect
existing protected receipt and request explicit fresh recovery on the same
canonical IDs. Only operation ID and phase are returned, no arbitrary
executor error or protected plan data.

Actual root-owned authorities, the exact protected policy reader and peer
adapter, signed owner client, independent intent enrollment, durable receipt
and shared lock integration in a real installed process, negative/positive
end-to-end and unknown recovery, and explicit initial installation approval
remain mandatory. This branch supplies a pure Go interface/fixtures only.
