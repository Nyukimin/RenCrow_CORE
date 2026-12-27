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

## Isolated fixed owner client

The native caller opens only the fixed XPC service in the privileged Mach
bootstrap namespace, configures the broker exact code requirement BEFORE
activation, and accepts only actual dictionary replies from UID0 after
per-message signing enforcement. It uses a bounded native asynchronous
reply wait, cancelling on timeout, never reconnecting or replaying an
unknown request. No listener is installed or executed by these tests.
Its protected local pin provider must verify actual enrolled client and
broker identities and current approved policy (not a caller-provided pin).
The actual self EUID/audit-session is obtained from the current task's
public TASK_AUDIT_TOKEN and libbsm APIs, never from the request.

The authenticated challenge reply additionally includes the opaque
server-generated connection ID. The client recomputes the current
PeerIdentity hash from its own OS EUID/asid, protected owner CDHash and
the gated broker's connection ID; separately checks original canonical
operation/module/release/operation ID, protected policy revision/digest,
nonce/epoch/expiry. First epoch is pinned on the same authenticated
connection; later change or connection change refuses; no automatic
reconnect. Duplicate or unknown reply fields fail before the signer.
ProtectedOwnerSigner accepts only the original approved invocation and
validated challenge, not an arbitrary bytes signing API. Signature is
canonical DER ASN.1 P256 (the actual signer must use SHA256 of
OwnerChallenge.Bytes and independently enforce owner intent). Final
reply must be an exact operation terminal receipt; no automatic recovery.

Actual nonroot self audit metadata test passed. In-memory fixture uses
an ephemeral P256 key, the actual OwnerBroker proof gate and a synthetic
executor (no root/service effect), client positive and modified
operation/module/release/policy/peer binding/connection/expiry rejection
before signer, epoch-change/reuse rejection, duplicate response rejection.
This is a protocol-positive fixture, NOT a live signed owner-client positive
or installed root service. No actual keychain, owner private key, signing
identity, service registration or authentication action. Native signed
owner/broker exact requirements, protected pin validator, independent
approval/signing anti-oracle, escrow-free credential management, actual
receipt/transport recovery and root installer remain required.
