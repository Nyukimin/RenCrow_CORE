# RenCrow owner live runtime control

Status: isolated implementation and test candidate. Production installation and
configuration must be approved and verified separately. The control operations
below do not restart CORE, Gateway, or a model process, install models, change
network permissions, or alter the existing user/agent identities.

## Contract

1. `agent <id> off` closes new admission for one registered CORE actor at the
   scheduler's canonical lock. Already admitted foreground waiters and existing
   GAME reservations are not discarded. An active owner-declared cooperative
   boundary (including the existing low-priority local-reading task) is requested
   to stop through its existing stop channel; other work finishes normally.
   `draining` means there is still work or a scan/reservation; `off` means the
   actor has no current admission. `on` wakes eligible existing work without a
   fixed idle wait. It can override a legacy static automatic pause explicitly.
2. `drain on` forbids *new autonomous discovery* while allowing explicit user
   foreground requests with the existing priority rules. Existing safe
   cooperative work can checkpoint/close; ordinary work drains normally. A
   previously committed GAME continues its exact controller/turns. Status
   reports outstanding work instead of pretending it is quiescent. Persistent
   scheduler-owned BOARD/private queues are deferred without being consumed
   while the admission hold is active, then resume after release; explicit
   foreground control remains available. The owner
   ends the maintenance admission hold using `drain off`.
3. The Gateway owns logical model/alias availability and routing. The CORE
   control client requests a versioned atomic action over the existing loopback
   Gateway. OFF prevents new requests to that route/target, not physical model
   unloading. Alias switches are limited to a configured compatible role profile
   and an existing verified model route. Existing active/queued requests retain
   the admitted revision and shared resource-group accounting. No model reload
   or unsupported physical weight swap is implied.
4. The local owner credential authorizes the management request. HTTP paths are
   direct loopback only, with exact `RenCrow_CMD` / `runtime-control` profile
   and the existing configured LocalAgentOps bearer token. The bearer is never
   sent through a proxy or redirect, returned in state, or placed in the browser.
   Feature activation does not widen BOARD, Tailscale, LAN, or public bindings.

## Owner CLI

All commands operate through the authenticated CORE application API, not
`launchctl`, signals, or OS process control. The CLI reads validated local
configuration and uses the existing LocalAgentOps credential internally.

```
rencrow control agents status
rencrow control agent shiro off
rencrow control agent shiro on
rencrow control drain on
rencrow control drain off
rencrow control drain off --expected-revision 1
rencrow control llm status
rencrow control llm target <configured-target-id> off
rencrow control llm target <configured-target-id> on
rencrow control llm alias <configured-alias> off
rencrow control llm alias <configured-alias> on
rencrow control llm switch <alias> <existing-role-profile> <verified-model-route>
rencrow control llm restore <alias>
rencrow control llm rollback
```

Use status to discover exact identifiers and the current revision. Each CLI
mutation reads the latest revision and performs a single compare-and-swap. The
agent operation has a stable request ID and a durable last-request receipt. An
unknown response is not an invitation to blindly resend: inspect status and
reconcile the actual intent. A `draining` state is not a failure or a completed
OFF state. `drain` is an owner choice, not an automatic pause of unrelated user
requests on each LLM switch. A persistent hold remains intentional across a
restart until the owner explicitly clears it.

## Persistent intent and preflight

Agent intent follows the active CORE workspace's private
`data/agent_runtime_control/state.json`. First use creates an owner-only file
and directory by atomic synced commit. No default file is written by a read.
The state's revision advances only after the durable commit. State read/corrupt
or unknown durable commit closes new actor admission rather than reopening an
intentionally disabled actor. Once its dedicated directory exists, loss of the
state file also fails closed; a never-initialized workspace has no directory.
Preserve the dedicated directory and state together in private backups (loss
of the entire directory is indistinguishable from a first-time workspace).
Previously admitted work is not killed.

For the **first installation only**, with the existing CORE registration and
listener closed by its installation owner, run the new local executable as
the existing service owner:

```
rencrow control init-drain-offline
```

This refuses an existing namespace, an active or indeterminate configured
listener, missing owner authorization, or elevated execution. It commits
revision 1 with autonomous drain held through the same scheduler CAS/state
store. The upgraded CORE therefore cannot start new autonomous work during
its initial verification. Prior queued/user work is not erased; explicit
foreground admission remains available. After all acceptance and the
installation's official maintenance release are successful, release with
`rencrow control drain off --expected-revision 1` and read back revision 2.
A revision mismatch refuses before mutation. A lost/unknown response or
unexpected revision requires status reconciliation, not a repeated release or
automatic rollback that would interrupt newly admitted work. During an
aborted installation, retain an exact initial state receipt in the private
rollback directory; remove the fresh namespace only if its identity and
initial bytes are unchanged. Never reset an existing state.

Gateway intent is its own owner-private versioned overlay (Gateway implementation
and `rencrow-llm control-init` own its format, initialization, and validation).
Before enabling the CORE `llm_gateway.live_control_enabled` flag, verify that the
new Gateway controller's explicitly provisioned owner token file matches the
existing LocalAgentOps owner authority, its initial private state was initialized
from the exact boot configuration, and persistent restart recovery is proven.
The new Gateway feature must be enabled locally only. The CORE flag defaults to
false; in that case the pre-existing static readiness behavior is unchanged.

When enabled, the CORE health checks require a valid authenticated owner intent
snapshot, the Gateway's matching `control_revision` on `/v1/models` and
`/health/ready`, and complete target/alias sets. Intentional OFF is reported
explicitly without degrading unrelated readiness. Missing/unverified identity,
a live target outage, unexpected exclusion, missing revision or contradictory
catalog state remain not-ready. The Gateway's boot-readiness optional target contract remains
separate from explicit live OFF. Existing CORE public-main legacy aliases
remain strict when the opt-in live control is disabled; no deployment-specific
optional alias configuration is imported. There is no blanket degraded-state bypass.

## Deployment/verification boundary

- First installation of this code/feature necessarily replaces the existing
  binary once under the installation's approved maintenance and rollback
  procedure; subsequent supported owner controls are live, with no service restart.
- Prior to installation, verify exact current versions, active requests and
  existing model identities; establish a real owner-authorized recovery route,
  byte-exact configuration/binary backups and a formal monitor maintenance
  contract. Never use a generic OS kill/restart as a substitute for live control.
- Use read-only status and then explicit approved synthetic test actions on a
  noncritical logical route/actor. Verify revision, accepted work, new-request
  behavior, health targets, no processes reloaded, durable restart behavior on an
  isolated copy, and precise rollback. Do not test by stopping a live model or
  losing an existing user task. A role/physical identity mismatch must refuse.
- Physical hot weight loading requires backend-specific demonstrated support;
  this contract does not implement physical model unloading/weight replacement.
- Current prototype uses the authorized API and local CLI; the public Viewer
  remains unchanged. Full real production actor/LLM-control acceptance is not
  claimed by passing mock/isolated tests.
