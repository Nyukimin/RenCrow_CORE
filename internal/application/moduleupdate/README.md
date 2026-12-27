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
