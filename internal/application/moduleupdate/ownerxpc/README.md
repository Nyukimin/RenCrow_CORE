# Native owner XPC boundary (isolated candidate)

Darwin cgo/Apple public XPC API bridge for the existing OwnerBroker. No
launchd job, service creation or privilege grant is performed by this
package. BindInstalledListener accepts only an already-provisioned fresh
inactive native listener at a fixed service name, effective UID0. A
separately reviewed root bootstrap must prove the actual launchd
registration and exact root-owned artifact. The pointer is a trusted
in-process native handle, never request data. Listener and handle are
process-lifetime; controlled service shutdown/reconciliation is an
installer/runtime requirement.

Each new accepted peer receives exactly one code-signing requirement before
activation via public xpc_connection_set_peer_code_signing_requirement
(macOS 12+; unavailable or error fails closed). Requirement pins Apple
generic anchor AND exact identifier AND Team AND exact CDHash. No broad
Apple anchor success alone, PID lookup or self-asserted flags. The root
enrollment verifier must independently validate actual installed signed
artifact, exact CDHash/Team/identifier, hardened runtime and absence of
debugging, library-validation disablement or unsigned-executable-memory
entitlements, securely read its protected registration, and reject
stale/revoked enrollment. This trusted adapter is required, not implemented
here. The pinned code requirement is applied by XPC to every incoming
message. Root policy maps exact enrolled peer identity/operation/module/
release; local peer euid and audit-session ID come only from XPC. A random
per-accepted-connection identity scopes the challenge. PeerVerified flags
are emitted only by a synchronous native dictionary delivery callback after
successful gate installation and actual enrollment verification; no
request can supply identity flags or a service name. Error events never
execute an operation; native error cancels the peer; invalidation releases
its handle. Up to 8 accepted connections; bounded dictionary payload,
strict JSON duplicate/unknown/extra-field rejection, replyable requests
only; fixed begin/recover and request IDs. OwnerBroker separately verifies
the independent owner-intent signature on its nonce/epoch/peer/policy/
manifest/expiry-bound challenge and owns durable replay protections.
No proof/credential logging. No ordinary agent bearer bypass. The proof
adapter and signed client with non-oracle owner-intent source remain needed.

A message's peer identity is gated on delivery; the synchronous verifier
can revalidate enrolled policy and EUID/session binding while the callback
is active, not claim continuously renewed OS signature evidence after
delivery. Do not use it as a reusable authorization token. Cancellation/
process loss during an already authorized action must follow the durable
existing journal, never blind retry. Root integration must preserve exact
policy/monitor lock semantics and installed fixed deployment adapter.

## Verification on existing unprivileged macOS

- Go compiled native bridge and tested pure enrollment/parse/live-delivery
  validation (synthetic evidence only); moduleupdate and ownerxpc race suites
  passed.
- Native C anonymous fixture on existing SDK compiled with -fblocks,
  -Wall -Wextra -Werror. Non-root listener/client in one process, deliberately
  unrelated receiving-peer requirement returned actual
  XPC_ERROR_PEER_CODE_SIGNING_REQUIREMENT, exit0. No service registration,
  owner signing, keychain, permissions or user authentication.
- This negative is not a signed-owner positive, real root Mach service,
  remote client, cross-user peer, root-owned enrollment, or installed
  end-to-end update test. Required before one initial formal admin
  installation: actual exact signed hardened owner enrollment and
  independently protected intent key/client anti-oracle, actual trusted
  root listener registration, correct shutdown/recovery lifecycle, native
  negative/positive through installed client, same-UID ordinary agent
  rejected, actual protected deployment/receipt/monitor integration and
  approved scoped policy. No claim that passwordless production is ready.
