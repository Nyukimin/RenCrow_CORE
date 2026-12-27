# BOARD thread lanes: controlled activation and validation

The existing actor-wide Scheduler reservation continues to protect foreground,
GAME, routine, and other actor-wide work. A named, reviewed external-peer
reply-only BOARD composition may execute independent thread lanes inside that
reservation **only** after the owner opts in and an independent physical-engine
witness establishes safe concurrency. The reservation is retained until all
children return. This is not unrestricted parallel agent execution.

## Admission

- Existing owner runtime-control authentication/profile/loopback policy is
  unchanged. `rencrow control board-thread-slots <actor> 1|2` is an owner CAS
  operation on the existing durable control state. No shell process management.
  Default 1 is serialized; setting 1 omits the optional durable slot field.
  Unsupported actor, ambiguous command, unknown revision or failed persistence
  is rejected. The status reports **requested** slots and a separate capability
  flag, never a claim of two physically running generations.
- The fixed, reviewed named external-peer composer/generator produces a
  reply-only emission from the authorized thread snapshot; no private-memory
  retrieval, tool invocation or delegation. Legacy composition or a custom
  callback cannot opt in. Actor capability is immutable for one startup and
  cannot be enabled by merely mutating a caller-owned map.
- Gateway's existing authenticated owner route registry is the capacity source.
  Alias/actor/role must match actual provider wiring. Effective capacity must
  equal the minimum of the actual target and shared resource gate; absence,
  unavailable/missing evidence, unknown readiness or mismatched revision is
  serial-safe. Ready target and live model catalog must confirm the same route
  revision. Gateway retains enforcement of its shared capacity and cancellation
  for actual generation; CORE does not duplicate a physical semaphore.
- A separately reviewed physical engine concurrency witness is **also**
  mandatory. The code has no production witness supplier by design, and does
  not start a model or perform a hidden benchmark. Without it the existing
  single-thread source remains unchanged and the owner cannot opt in. A
  configured target capacity or successful short request alone is not proof of
  safe concurrent model inference. Enablement is a distinct acceptance step.
- A route revision or health/effective-capacity change, owner OFF/slot reduction,
  foreground waiting, GAME reservation, or autonomous drain closes further
  replenishment. Existing admitted children retain their original receipt
  paths and the actor reservation; no arbitrary task cancellation. A future
  durable ingress close/seal integration must apply its existing maintenance
  predicate inside the same Scheduler lock before any refill.

## Ordering, scope and limits

The Inbox does not expose a canonical thread creation token or sequence.
A provisional lock is scoped by the already pinned actor/journal and
channel/thread ID solely to exclude concurrent same-thread processing. The
ordinary runner performs canonical ReadThread validation before claim and then
resolves its exact canonical session. No new authorization or read/claim/ACK
shortcut is introduced. The complete bounded Inbox snapshot orders same-thread
eligible heads by verified message creation time; equal head timestamps without
canonical sequence are left pending rather than inventing order. A deferred
head blocks only its own lane. New unrelated threads may refill a free slot at
the ordinary heartbeat cadence. Batches are bounded, and subsequent work is
rediscovered through the durable Inbox; work is not dropped to fit capacity.

## Verified isolated behavior

- Actual Scheduler plus local HTTP BOARD wire fixture: A1 holds one lane;
  B and a newly arriving C independently complete canonical claim, durable
  fixture outcome and ACK before A1 releases; A2 completes only after A1,
  with no duplicate claim or ACK. Canonical membership failure defers that
  lane, not unrelated B. Ambiguous same-thread timestamp stays pending.
- Real shared reply-only composer/generator race exercise with two synthetic
  provider requests: thread prompt/response isolation and reply-only
  restrictions hold. Existing session locks remain per canonical SessionID.
- Real new SQLite database: distinct same-responder thread Accept/Commit,
  exact independent publication leases, duplicate lease rejection.
- Owner policy authorization, CAS, durable state readback, unknown or invalid
  capacity/route identity, stale revision, legacy/custom exclusion, explicit
  synthetic physical witness and disabling slot 2 with an admitted child held.
- Gateway target/shared-group quota, priority, cancellation and live route
  revision tests remain independent. Physical model parallel capacity is not
  inferred from synthetic tests.

## Rollout/rollback

No production capability is enabled by these changes. Deploy and validate
ordinary owner control and the capacity projection under the existing formal
maintenance procedures first. Validate protected ingress-seal integration, actual
per-engine concurrency and the route witness using non-production capability
tests before enabling named responders. Unknown/one-capacity routes retain
serial generation. The durable optional slot field is absent by default; after
a deliberate owner opt-in an older decoder will safely refuse the newer
state. For an authorized downgrade, return all requested slots to 1 via the
owner control, allow admitted work to finish, confirm the prior schema and
bytes, then use the formal rollback. Do not erase owner intent or bypass its
version checks.
