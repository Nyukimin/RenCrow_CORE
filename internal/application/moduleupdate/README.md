# Pure module update contract

This package does not install or register a privileged service. The only
public input is the operation ID, canonical module ID and approved release ID.
All logical service IDs, domains, executable identities and artifact digests
originate in the trusted root-owned manifest. A production adapter must
resolve a logical ID using an independently protected exact service binding
(including actual launchd label, domain and verified plist). Never construct
a label, path, command or privilege domain by string substitution or from
the caller's text. Adapter implementation must validate
actual protected manifest ownership and authorization; there is no fallback.

The Authority lock must be an exclusive, non-blocking cross-process lease
shared with the real monitor's reconciliation/maintenance lock. The Store
must persist atomic compare-and-swap journals with fsync and protected
ownership, return independent copies, and retain terminal receipts
for duplicate detection. A valid adapter records the exact operation ID,
module/release, ManifestSHA256, PlanSHA256, deadline, target service labels
and domains, old PID/epoch and identities, new artifact identities, and all
non-target baseline PID/epochs; LastWitness is the last verified
per-service observation. Root monitor may treat only listed targets as
planned transitional state while matching authenticated hold exists; unrelated
faults and changes are still failures. Do not simply suppress overall monitor
health or clear a pending receipt on restart.

Execute backups of all target services before reverse dependency stop,
dependency-order install/start, exact readiness, and commit only verified new
target instances into the monitor baseline. Any different service's PID,
birth epoch, installed identity or health must remain unchanged at every
step. A stopped witness must prove both absence of the exact running service
and its installed artifact identity where known; a running witness must
prove exact bytes/version/service identity independently of the process's
self-report. Intentionally stopped unrelated services are explicit in the
trusted manifest and preserved. For a running external service, every
direct/transitive affected dependency edge must be explicitly listed in
that service's protected ToleratesProviderRestart (a subset of DependsOn).
Otherwise a cross-module update is rejected. The immutable plan enumerates
TransientDependents. Only after mutation begins, their health may temporarily
degrade while the exact process remains known, running, same PID/birth epoch
and verified executable identity. No operation targets these dependents.
Before either terminal baseline commit, all must have recovered; bounded
read-only observation until deadline permits delayed readiness without
suppressing unrelated faults. The same policy applies during rollback.

A failure or cancellation after a durable Pending record cannot be retried
blindly. Recovery explicitly authorizes the same operation ID, matches the
manifest and plan digests, requires an independently verified terminal
Applied/NotApplied result for the pending action, and uses its own bounded
RecoveryDeadline. Unknown results or unrelated changes remain held. A
partially applied action that cannot be proven terminal is not automatically
restored. Rollback stops only exact target identities, restores verified old
backups, starts targets in dependency order and commits verified restored
instances. The rollback direction and current step are durable. If no
mutation began, exact unchanged baseline suffices; backups may be retained
for audited cleanup. Stop must be preceded by real ingress closure/drain and
secure terminal proof; generic HTTP completion alone is not sufficient.

Tests use a non-privileged in-memory CAS journal, synthetic service witnesses
and an executor fixture. No actual host control, root credentials, privileges,
model lifecycle, configuration publication or install authority are implied.

See [planned module update](../../../docs/planned-module-update.md) for the protected monitor bridge and EcoSystem contract.

## Unix deployment file adapter

`DeploymentExecutor` implements the pure Executor contract only when every
explicit authority port is present and the process has the expected effective
UID (production default root; package-private non-root fixture only). The
catalog supplies exact protected logical-to-launchd bindings and borrowed,
already securely opened protected directory descriptors for three fixed
basenames: installed executable, adopted candidate, and per-operation backup.
The adapter validates descriptor ownership and mode, rejects path components,
symlinks, hardlinks, special modes, group/world-writable files, mismatched
UID/GID, and non-root-owner-writable files in root deployment. Backup directory
must be private. The broker must ensure the *entire descriptor-opening chain*
and ACL/ownership are trusted; checking only the last path segment is not
sufficient. There is no arbitrary path/command interface or fallback.

The adopted ArtifactRecord matches the EcoSystem build-identity contract:
component, full clean source revision, build ID, module/main package,
platform, executable ID, exact SHA256 and byte count from the accepted
artifact. All candidates are checked while backing up, before any service
stop. GoBuildStampVerifier checks embedded VCS/platform/module/main metadata;
the protected catalog must independently authenticate the adoption and
launcher must prove actual live build identity and PID/birth epoch. Synthetic
tests use an explicit fake verifier and launcher, not the real build system.

The old file is opened no-follow, independently hashed, copied to a new
private stage with exact old UID/GID/mode and verified bytes and fsync, then
published without replacement as the backup. Installation and restoration
write/fsync a fresh staging inode, verify digest and metadata, recheck the
unchanged current inode, atomically rename within its protected directory,
fsync the directory and read back the published file. The old inode is never
overwritten. Protected source/destination directories, no-follow openat,
same-inode checks and staged digest verification are necessary; races in
untrusted writable directories are not asserted safe. Existing deployments
with user-writable executables or parent ownership that cannot meet these
requirements need a separately reviewed placement migration, not a relaxed
guard.

The DeploymentGuard must bind each pending operation to the authentic owner,
root-protected journal and same monitor lease; it provides real drain,
terminal physical proof and target-only monitor baseline adoption. The
DeploymentLauncher provides exact mapped validation/stop/start plus an
independent runtime witness. Existing resilienceStackOperator can implement
the lifecycle part, but its ordinary launchd PID and readiness alone cannot
establish the loaded executable digest/epoch. A physical completion proof
is required for ResolvePending; absent proof is Unknown, never implicit
failure or permission to replay.

No live privileged broker, deployment catalog loader, real launchd adapter,
actual executable-file ownership changes, or production model actions are
installed/performed by this package.

## Protected adopted-release catalog

The privileged broker invokes `OpenProtectedCatalog` with its already
configured, fixed root policy path and trusted complete Manifest. Do not expose
the path as a request field. The policy schema
`rencrow.module-deployment-catalog/v1` pins the exact ManifestSHA256 and each
logical service's actual label/domain/plist, installed executable directory
and basename, UID/GID, runtime UID, allowlisted exact digest→Identity,
optional read-only ObservedBuilds, and explicitly adopted update candidates.
Mutable service images require complete adopted build evidence (including old
rollback identity). The read-only external services can have protected
identity evidence without an approved update. All module services must have
a matching approved release before AuthorizeRelease passes.

Production checks effective UID 0, opens "/" with directory/no-follow flags,
and securely opens every canonical absolute path component via openat on the
previous verified descriptor. Every ancestor must have the protected owner,
no group/world write and no extended ACL. Darwin checks extended ACLs on
the open descriptor through libc, Linux checks POSIX ACL xattrs; unsupported
build/platform or ambiguous ACL state fails closed. Protected file reads
reject symlinks, hardlinks, unsafe mode/owner, unknown/duplicate JSON fields,
and manifest mismatch. Existing user-writable or ACL-bearing deployments
must be migrated through separately reviewed installation; do not relax the
catalog. Fixed plists are validated for protected placement here; actual
launchd plist contents/label/identity must additionally be verified by the
existing lifecycle operator. There is no path guessing, arbitrary command,
or service registration in this package.

`OpenObserved` returns the opened verified installed-image fd, its fixed
path, file/runtime ownership, and independent copies of the approved identity
and adopted-build maps. The actual process witness must compare the loaded
image's device/inode, PID/birth epoch, UID, verified artifact digest and
adopted build metadata; a pathname alone is not evidence. The catalog
returns only declared protected file handles for an approved operation,
uses a deterministic operation/service hash for backup basename, and never
overwrites an earlier backup. No owner credential, service or actual host
configuration is loaded or modified by fixture tests.

### Explicitly observation-only services

Only a Manifest module with `ProtectedOnly=true` (no releases), no
catalog Updates and no BackupDirectory enters the read-only exception.
A protected policy must declare every actual service binding, installed
file/directory owner and runtime UID. For its plist, PlistOwnerUID is
explicit; optional PathOwnerUID declares a distinct directory owner for an
installed image, otherwise it equals file OwnerUID. The adapter may observe
root- or that exact owner's directory ancestry without group/world-write,
using O_RDONLY/O_DIRECTORY/O_NOFOLLOW descriptor traversal. Policy,
updatable installed images, candidates and private backup directories
retain their prior strict root-only protection.

On Darwin only, observation-only ancestor/file/plist ACLs may contain
exclusively validated deny ACEs; native descriptor ACL iteration rejects
any granting, invalid or uncertain entry. Linux and unsupported systems
do not infer an equivalent deny-only contract. This exception adds no
write privilege. ProtectedOnly modules cannot authorize a release or obtain
deployment FileRefs. Multiple read-only services may reference exactly the
same protected installed path only if their file/owner and approved identity
maps agree; duplicate update destinations and aliases resolving to the same
inode under differing paths remain disallowed.

OpenObserved hashes the pinned fd and independently reopens the exact path
to check the same device/inode, owner/group/mode, size, ctime/mtime and bytes.
It exposes ChangeTime/ModifyTime and a bounded Revalidate callback; the
runtime witness adapter must revalidate after collecting the independent
loaded-image/birth-epoch evidence. A user-owned writable image can change
outside the observer's control; these are point-in-time file observations,
not a proof of arbitrary process memory or model completion. No lifecycle
or root-policy mutation is permitted for an observed-only service.

For existing group-writable ancestor directories of ProtectedOnly services,
the protected policy may explicitly list exact canonical ancestor path →
expected numeric GID in Installed.GroupWritableAncestors or
PlistGroupWritableAncestors. Each listed path must be an actual ancestor
(including the immediate parent) and is verified on every descriptor walk:
owner is root or the declared path owner, group-write is present, GID is
exact, world-write is absent, and the existing no-grant ACL requirement
holds. Missing, extra, stale, mismatched, wildcard, symlink or unapproved
group entries fail closed. These declarations do not apply to the image
file itself, an update target, candidate, policy, or backup directory.
They grant observation only and cannot authorize mutation. The fixed
loaded-image path and descriptor identity/hash/ctime are rechecked before
and after the external process witness; a group-authorized writer remains
capable of changing the tree outside observation, so no stronger continuous
immutability or physical model completion guarantee is inferred.
