# Production admission after isolated module-update fixture acceptance

## Demonstrated and not yet demonstrated

The isolated macOS root/XPC fixture exercised one separately authorized
privileged setup, exact signed-client/owner proof, forward update, reverse
update, and an intentional Start failure followed by same-operation recovery
returning rolled-back. Actual loaded image inode and digest matched each
terminal result. The independent deadline watcher removed all temporary
registrations, processes and root-protected fixture files; the existing
monitored service process identities and readiness were retained.

The separate transport-disconnect/lost-response case is simulated, not
an injected physical communication failure. Production owner persistence,
production module policy, all-process drain and direct external model
physical identity remeasurement are not enabled by the fixture.

The candidate post-authorization fixture setup starts enrollment after
the initial owner administrator action. The new private-pipe single-use
challenge binds the exact expected artifact, live code identity, PID and
canonical P-256 public key. Merely compiling or testing the negative case
does not prove positive root-spawned non-root audit-session and Secure
Enclave admission on the installed machine.

## First production target: CORE only

Do not deploy a general operating-system command bridge, unrestricted
passwordless sudo, or a public signing oracle. Retain the existing monitor's
root-protected lock, target allowlist and normal unrelated recovery.

Start with one explicitly reviewed mutable module; others are
observation-only. Verify actual launchd job, process user, wrapper, build
revision, digest and loaded application inode. The shared system shell in
ProgramArguments[0] is not the application binary. Preserve the launchd
label, non-root run identity, arguments, environment, property settings
and dependency graph.

A protected module-specific executable and wrapper may be installed once.
The isolated migration candidate was verified against an existing live
configuration: only the exact final application exec path in the startup
wrapper and the corresponding launchd wrapper argument change. All other
plist fields and shell content remain identical; shell and plist syntax
checks passed. This is not a runtime migration. Wrappers dependent on
their own location, sourced configuration or working directory require
independent review.

An initial administrator-approved setup must authorize only the exact
migration target and reviewed identities, including rollback. The root
broker can be installed inert with a conditional one-use migration intent
while the old service stays live. It must meet the actual owner and drain
conditions before the migration proceeds. That makes owner waiting
independent from a short operation timer, and avoids requiring a second
OS password merely because safe execution was not immediately available.
A new target or privilege scope never comes from a routine update request.

## Persistent owner intent

Use the existing production owner-XPC contract, not the fixture transport
or its ephemeral key. The dedicated installed hardened client must satisfy
a root-approved Apple-signing requirement, Team, identifier, CDHash and
protected executable identity. A device-bound, persistent, nonexportable
P-256 key must have an OS-backed access rule identifying the dedicated
client; another process with the same UID must not gain signing authority.

The pure persistent-owner contract binds independent owner approval to
the exact challenge/invocation, manifest, policy and enrollment revision;
it consumes that approval durably once and revalidates the key and client
before and after typed signing. Wrong UID/code, fixture/ad-hoc identity,
wrong key, altered/replayed/absent intent and weak key storage are denied.
This does not implement the actual native persistent Keychain adapter or
the independent authenticated RenCrow owner-approval bridge. Actual
runtime access-group/code constraints, hardware residency, login/unlock
behavior, revocation, and no repeated prompt for already authorized
routine use must be demonstrated. No user password, private key export,
software fallback or Keychain ACL relaxation is required or authorized.

## Accept new releases without repetitive administrator enrollment

The fixed initial root-approved catalog must evolve safely. The separate
signed release-intake contract validates a trusted release-approval key
different from the owner-intent key, exact repository/module/service/build
identity, canonical signed document, contiguous sequence and predecessor
digest. An exact last-record retransmission is a no-op; altered/forked
history and prior release ID reuse are denied. A document cannot grant
a new module, arbitrary file path, command, environment or privilege.

Verification alone does not publish a release, prove artifact bytes, or
authorize an update. The protected importer must independently check
actual bytes and the Go build stamp under the root deployment lock,
then publish matching immutable manifest/catalog/ledger generations
through one durable atomic pointer/CAS. Unknown state is reconciled, never
blindly retried. Owner intent remains a separate operation; a trusted
release signer is not an unrestricted root-operation signer.

A trusted production release issuance path, actual root filesystem
publication adapter, and root-protected catalog admission remain distinct
installation and acceptance gates. Do not substitute an ordinary agent's
claim of a build or a newly supplied public key for approved release
authority.

## Real drain, monitoring and final acceptance

The root factory intentionally requires positive owner receipt authority
and independent physical runtime continuity evidence. Never set
AllProcessWorkAttested, ExternalTerminalAttested or remote epoch evidence
without real proofs. Seal all new ingress, then show exact terminal or
resumable checkpoint receipts for accepted work, and external terminal
or cancellation outcomes. Unknown foreground/autonomous/external work
must not be silently discarded.

The first real CORE acceptance must demonstrate root owner enrollment and
negative wrong-client/owner/module/release/replay cases; protected immutable
release catalog and rollback artifacts; actual positive drain and external
continuity receipts; planned CORE-only update without non-target service
or physical model restart, while a real unrelated fault remains
detectable; actual new loaded image/readiness; and exact rollback and
same-operation recovery without duplicate work, including durable result
after a deliberately lost response. Ordinarily admitted operations
must not require another OS administrator password.

Until these gates are implemented and positively proved, leave production
authorization disabled. The real isolated fixture is evidence for the
native privileged path, not authority to widen that path to production.

## Verification branch follow-up: durable file store and scoped continuation

The follow-up code adds a descriptor-protected Unix single-pointer store.
It uses an immutable canonical generation file, a durable pending old/new
pointer witness before atomic replacement, directory fsync, and exact
old/new reconciliation after interruption. Divergent or corrupt files,
wrong modes, symlinks, hard links, ACL violations, forged predecessors and
unknown settlement fail closed. Tests use an actual private non-root
filesystem fixture, including interrupted before/after-rename recovery
with a fresh reader. This does not test a physical power loss or create
the root production store. The real monitor's exclusive root lock,
genesis provisioning and production catalog wiring still have to be
verified together.

There is also a separate CORE-only retained-work contract. It admits
only an authoritative complete, sealed census whose external work has
either a genuine terminal receipt or an independently durable exact
CORE checkpoint linked to the same non-target Gateway's exclusive
operation custody, with no re-dispatch. The same Gateway PID/epoch/image
must be witnessed immediately before and after the CORE transition;
duplicates, stale/unknown work, mismatched epochs, missing durable
custody/checkpoint and plans that also stop the Gateway are rejected.
This is not the physical engine drain contract, and cannot assert that
all other CORE process work was attested.

The latter permits a future CORE-only update without needlessly waiting
for unrelated Gateway/model work, but requires actual durable per-request
ownership and continuation adapters. Existing HTTP completion, active counts
or a closed stream do not constitute a real terminal or custody receipt.
No production authorization may be enabled until those adapters and the
remaining owner domains are verified with actual work.
