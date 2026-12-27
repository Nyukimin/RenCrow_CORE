# Fixed owner-client fixture candidate

Local compile/fixture only. Do not run --prepare-explicit-fixture before
the separate exact user-approved temporary enrollment/real fixture
installation. Native client opens only
com.rencrow.owner-module-update.fixture in privileged Mach namespace,
never the production service. Broker identifier is fixed
com.rencrow.owner-module-update.fixture.broker, client identifier
com.rencrow.owner-module-update.fixture.client. The real root broker and
test job are separately provisioned, not created here. Approved tuple:
fixture-first-acceptance / fixture / fixture-v2, explicit recovery same
tuple; fixture-restore / fixture / fixture-v1, explicit recovery same
tuple. No arbitrary command, module, release, operation or raw sign API.

Actual future flow: review and sign the dedicated hardened executable
with approved valid Apple identity and no debugger/library/JIT/unsafe
entitlements; independent root installer verifies exact artifact and
actual signature. The executable first checks its live exact code
requirement (Apple anchor, identifier, Team and CDHash, hardened flags,
forbidden entitlements). Before a root policy exists the CLI may only
generate a nonpermanent Secure Enclave P256 key following explicit
fixture enrollment approval. No private export or software fallback.
It emits only public identity metadata and public X9.63-to-SPKI DER in
base64 plus SHA256 DER fingerprint; redirect this public receipt to a
private scratch if desired. Actual hardware support for nonpermanent
Secure Enclave key and returned hardware/nonpermanent attributes has
not been tested. If OS rejects it or does not explicitly attest the
attributes, exit nonzero; no persistent Keychain fallback.

Keep that same process alive holding the opaque SecKeyRef. Separately
approved root fixture installer provisions canonical compact UTF8 Go JSON
(no newline) at /Library/Application Support/RenCrow/owner-module-update-fixture/client-pin.json:
Self {Identifier,Team,CDHash,UID}, OwnerPublicSPKI, OwnerPublicSPKISHA256,
Pin {BrokerIdentifier,BrokerTeamID,BrokerCDHash,OwnerCDHash,OwnerUID,
Policy {Revision,ManifestSHA256}}. Fields in this order, case-sensitive
canonical Go encoding. Public key and fingerprint must match process's
own receipt; protected file descriptor walk rejects symlinks, untrusted
owner, mode, link, ACL, noncanonical bytes. The client revalidates the
pin/self image each use and existing native signed broker gate validates
root peer. This is an OS-protected root manifest, not an independent
digital signature on the JSON. The root policy authority must bind its
actual immutable digest and owner proof under the shared lock.

The only stdin actions are exact continue-fixture, recover-fixture
(after unknown forward result), restore-fixture (after committed
forward), recover-restore-fixture (after unknown restore). Each
wait up to 5min, each exchange max90s, no automatic retries. Same
accepted operation recovery uses a fresh challenge, same retained
key and same fixed operation; confirmed rollback is terminal, not
replayed. Initial commit without verified restoration is exit3.
No generic signing/remote commands. Actual signer only accepts
one exact approved invocation plus validated challenge, P256
SHA256/ECDSA X9.62 DER; the native function exports PUBLIC key only.
The CLI itself is fixture-only and not an unattended production
owner-intent oracle.

Verification: Darwin Go/cgo native arm64 compile; nonroot tests check
fixed forward/recovery/restore IDs, in-memory toy P256 public fingerprint,
ad-hoc test executable denied, existing ownerxpc protocol tests and
race PASS. No actual native key generation, signing, Keychain access,
root operation, fixture installation, user input or production service
touch. Real signed client and SecureEnclave support positive, protected
pin integration, real temporary root fixture XPC acceptance/recovery/
withdrawal and user approval remain outstanding. No production privileges.

Optional third scope (separately explicit after v1 restore):
failure-fixture selects fixture-failure-acceptance / fixture / fixture-v2,
with expected durable RolledBack terminal (a Committed result fails this
test). On unknown, recover-failure-fixture selects only OwnerRecover for
the same exact operation. This is a deliberate fixture-only failure path;
no production action. No extra retry or selector. Updated fixed-scope and
race tests passed. Actual fixture execution remains unverified.

## Explicit ad-hoc exact fixture mode (not production)

Separate flag --prepare-explicit-adhoc-fixture, available only when the
candidate is built with fixturecrypto tag. Exact fixture client ID,
actual ad-hoc plus hardened runtime flags, forbidden entitlement absence,
live exact identifier/CDHash check, empty Team, full file SHA256 from
actual self image. No Apple anchor in this explicitly fixture-only mode;
the normal Apple-signed production client still rejects this mode.
Fixed root protected client and broker artifacts are independently read
by descriptor/no-follow, root owner, no group/other write, no ACL,
single regular link, stable inode/size/timestamps and full SHA. Fixture
native client uses exact identifier/CDHash gate and privileged fixed
fixture MachService, and still validates UID0 responses. Fixture scope
allowlist is enforced both in standalone selectors and native client
request path. No arbitrary service, root command or production module.

Canonical pin schema extends Self fields in declaration order
Identifier, Team, CDHash, Mode, SHA256, UID; Pin fields begin Mode,
OwnerSHA256, BrokerSHA256 followed by prior exact broker/owner/policy
fields. Mode is adhoc-exact-fixture. Full hash and CDHash are pinned by
separately approved root fixture installer; Team fields empty. Actual
self SHA must match the root-protected installed client copy. Protected
broker SHA must match independently; current signed identity still
enforced per XPC message. Root pin is not caller supplied.

Swift typed SecureEnclave.P256.Signing.PrivateKey is retained in the
same process via static Swift/C ABI. No private dataRepresentation,
software fallback or export; public x963 only. Swift signs the exact
validated challenge bytes via CryptoKit SHA256/P256 DER, under typed
fixed invocation signer. There is no external sign-digest endpoint.
No actual key generation or signature performed by this candidate.

Build on existing macOS with Xcode SDK, using a temporary private
directory for Swift static library:
  xcrun swiftc -emit-library -static -parse-as-library -module-name RenCrowFixtureKey cmd/rencrow-owner-fixture-client/swift/FixtureKey.swift -o "$tmp/libRenCrowFixtureKey.a"
  CGO_LDFLAGS="$tmp/libRenCrowFixtureKey.a -L$(xcrun --show-sdk-path)/usr/lib/swift -L/usr/lib/swift -lswiftCore -lswiftFoundation -framework CryptoKit" go build -tags fixturecrypto -ldflags="-linkmode external" -o "$tmp/client" ./cmd/rencrow-owner-fixture-client

This build was completed successfully on existing arm64 Mac. Duplicate
Swift-library linker warnings are nonfatal; no user-installed runtime
or library. No actual signing/key creation/fixture startup. Go normal
race tests, Swift-tag compile/tests, unsigned/unhardened self rejection
and no production/fallback mode/scope tests passed. A separate actual
hardened ad-hoc exact XPC positive/negative and CryptoKit SecureEnclave
proof was reported by the parent experiment; this candidate still needs
its own explicit authorized exact signing/enrollment and installed root
fixture end-to-end verification. Do not infer production authorization.

## Isolated fixture acceptance and post-authorization enrollment

The explicit ad-hoc, digest-pinned **fixture-only** acceptance path has now
been exercised on macOS arm64 with one separately authorized initial root
installation:

- Native authenticated XPC, same-process opaque Secure Enclave owner
  signature and protected exact image witnesses: passed.
- Benign fixture v1 → v2 and v2 → v1: committed. Downloaded or arbitrary
  binaries were not used; the separate signed test images matched their
  actual mapped inode and digest.
- Deliberate Start failure: an unknown outcome was reported, followed by
  exact **same-operation** recovery on a new XPC connection returning
  rolled-back. The restored v1 mapped image/digest was independently
  confirmed. This is not evidence of a packet-loss or actual transport
  disconnection injected during a side effect.
- Independent deadline watchdog: all temporary fixture registrations,
  files and processes were absent after expiry. Non-target services
  retained their process identities and readiness (33/33 with identical
  observed PID/start epochs). The gateway reported all 11 readiness targets
  ready and both local model health endpoints returned HTTP 200. Separate
  direct process-identity remeasurement of the external model host was not
  obtained during this particular trial; gateway readiness alone is not
  proof of that remote physical process identity.
- No production module was authorized or changed. Production permanent
  owner enrollment, module migration, and drain/continuity integration
  are separate gates, not covered by this fixture acceptance.

To remove an avoidable operator timing problem, the new separate
`--prepare-root-enrolled-fixture` mode allows the initial approved root
installer to launch the exact root-protected fixture client as the
approved non-root owner. A private inherited pipe conveys a fresh
single-use nonce; the client signs a domain-separated transcript binding
that nonce, its PID, full artifact SHA-256, live CDHash and canonical
P-256 public key. Root must separately prove child identity and the
actual OS audit session, and verify the signature before pinning any
key. The owner approval wait occurs **before** enrollment and therefore
does not consume the fixture operation deadline. An independent
post-authentication setup timeout/watchdog remains necessary.

The new client mode is compiled and has positive/negative synthetic
transcript coverage, including malformed and replayed proofs and
non-root-parent denial. It does not claim actual root-child Secure
Enclave enrollment, which still requires the separate authorized
end-to-end trial. It is intentionally unavailable to the production
owner listener and does not establish a persistent key.
