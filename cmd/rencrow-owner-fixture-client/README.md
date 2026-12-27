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
