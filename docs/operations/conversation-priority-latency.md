# Conversation priority and low-priority routine admission

## Measured distinction

A single short BOARD request addressed to one local agent was stored
successfully, but was still unread and unclaimed more than 17 minutes
later. The ordinary BOARD test principal was an agent, not the authenticated
owner-browser principal, so it exercised the normal-priority route. The
public heartbeat projected an active routine/reading activity while the
Gateway chat target reported no active or queued requests.

An independent one-request model-only smoke test through the same
official chat execution alias, with the physical resource group idle at
admission, returned the correct answer in 1.967 s (Gateway generation
1966 ms, queue 0 ms; 65 input and 2 output tokens). The independent
engine logs agreed in completion time and token counts (short decode
12.16 tokens/s). The engine log did not record the complete Gateway
request identifier, so this is a strong time/count correlation, not a
second independent request-ID attestation. It is not a throughput
benchmark or a test of concurrent load.

The delay therefore existed before this BOARD request entered generation.
The projection alone is not a complete proof of the exact running
routine lease. Actual deployed-source inspection shows two structural
contributors: discovery unconditionally returns a due routine ahead of
BOARD, even if the due routine is low priority; and an active non-idle
routine blocks BOARD discovery until its slot returns. The existing
structural stale-item fairness and normal BOARD authentication remain
necessary independently.

### Completed pre-fix request: a second delay after claim

The same untouched, ordinary BOARD acceptance probe eventually returned
the correct answer. Its exact recipient receipt separates the stages:

| Stage | Elapsed |
| --- | ---: |
| Stored to body read | 42 min 33.754 s |
| Body read to first claim | 5 ms |
| First claim to observed reply | 76 min 21.084 s |
| Stored to observed reply | 118 min 54.843 s |

The running version had not changed. CORE logs show the same BOARD work
identity starting, returning without a reply, then starting again. The
first matching chatworker generation began about 1.394 s after claim;
Gateway queue was 0 ms and the attempt failed after 58.608 s. CORE
returned about 60 seconds after claim. This matches the existing 75 s
processing lease less 15 s reserved for publication; the precise
upstream reason for failure is not available in the recorded Gateway
event. An incomplete durable outcome is deferred until the lease due
time, and is not acknowledged.

The second attempt began 75 min 10.394 s after the first Gateway
failure. During the intervening window the same actor's other Worker
jobs produced 49 successful generation records and six failures,
including background source analysis and link summaries. These records
establish intervening work, not a continuously occupied actor lease or
proof of each individual admission reason. The successful final
chatworker event recorded 0 ms Gateway queue, 10.683 s generation,
1,703 input and 41 output tokens, with the BOARD reply observed about
4 ms later. The two CORE runner events have the same work identity;
the Gateway events are strongly correlated by actor, role and time,
not by an end-to-end BOARD request ID. There was no resend.

The original priority correction alone is insufficient in a short
retry gap: a pending BOARD item is skipped before its lease is due,
so admission can incorrectly treat the queue as empty and start a
long low-priority routine that cannot safely be preempted. This is
distinct from ordinary Gateway queue delay or slow decode.

## Admission fix: explicit user-selected order

The operator explicitly selected direct user dialogue first, BOARD second,
all other ordinary work third. The earlier three-BOARD burst quota would
allow lower-class work to overtake a pending conversation, so that
cross-class quota is removed. Existing permission, structural retry
fairness *within* BOARD, durable ownership, explicit critical-work
admission and physical capacity restrictions are unchanged.

- Authenticated direct dialogue takes its existing foreground actor
  reservation. A high-priority foreground waiter takes precedence over
  BOARD continuations, including an already admitted owner-browser
  request, at its existing safe boundary. A pending foreground waiter
  prevents background admission. Request priority cannot be derived from
  untrusted text.
- When an actor is free, select a ready, authorized BOARD item ahead
  of every noncritical due routine or private background task. Within
  BOARD, the existing authenticated owner-high/FIFO and structural retry
  preference remain authoritative. Background work can run when no
  higher-class work is admitted; a continuous BOARD backlog intentionally
  delays it. We do not artificially promote background work after three
  messages.
- A routine or private task already executing does not lose ownership.
  For noncritical background work, BOARD can request a cooperative
  handoff using the task owner's existing stop channel. A routine owner
  must explicitly declare durable checkpoint/resumption support; an
  unproven system job remains running until its owner returns. Private
  text work retains its existing durable queue stop contract. Direct
  foreground admission uses the same safe rule. The actor's next runner
  is not admitted before the current owner returns.
- Preserve a non-executable, bounded pending-retry admission hint from
  the same fully scanned, authorized BOARD inbox when there is no ready
  BOARD candidate. A valid short retry window (at most 75 s) prevents
  starting other noncritical routine, private or optional idle work
  before the existing conversation can retry. This neither claims
  early, acknowledges, restarts the lease nor reserves another slot.
  Other ready BOARD threads remain runnable and foreground admission
  remains available. Explicit critical work retains its safety admission.
  Structural failures, stale hints, unauthorized items, and expired or
  unbounded waits do not create an admission hold. The separately
  authorized thread-batch planner preserves the same hint only from a
  valid deferred thread head. Normal heartbeat discovery rechecks the
  original due time rather than busy-spinning or starting a separate timer.
- Keep the actor reservation count, distinct thread execution policy,
  Gateway resource-group capacity and model configuration unchanged.
  In particular this does not interrupt active unrelated physical
  generation or increase/reduce model concurrency.

Regression tests cover more than three BOARD requests without a routine
overtaking, direct dialogue ahead of high-priority BOARD at a safe
handoff, normal BOARD ahead of a cooperative high-priority routine and
equal-priority private work, critical safety admission, owner
authentication, reading checkpoint ordering, and existing structural
stale-item retries. The retry-gap regression exercises the real scheduler
sequence (first attempt, short defer, retry, other routine) and scoped
synthetic HTTP claim/reacquire/ACK, ready other-thread work, unauthorized
or stale metadata, expired windows and the batch admission boundary.

An already executing routine without verified cooperative checkpoint
support is still not forcibly stopped. The physical Gateway's existing
resource limits are not changed; other actors' active inference and
noncooperative work can affect elapsed response time. These guards do
not establish a hard production response-time SLO. Actual production
deployment and a post-update BOARD latency remeasurement are separate
acceptance steps; a successful isolated test is not evidence that the
running service already uses the fix.


## Post-update observation: legacy heartbeat admission

The explicit-order version was deployed and a single, new authenticated
BOARD request completed without resend. Stored to reply was 7 min
6.761 s (from the prior 118 min 54.843 s, about 16.7 times faster).
Stored to body read was 414.756 s, read to claim 22 ms, and claim to
reply 11.983 s. The matching Gateway event recorded queue 0 ms,
10.477 s generation, 1,716 input and 42 generated tokens; the engine
reported approximately 20.20 tok/s decode. Scheduler delay, not
physical token generation, remained the dominant interval.

At the service startup, the configured legacy Gmail intake and X
bookmark heartbeat requested the existing shared collection worker.
The Gmail task started before the normal scheduler discovery and held
the actor's reservation until its successful completion. X was then
deferred by capacity. The normal BOARD user request was discovered
immediately afterward. The generic legacy Heartbeat worker used the
manual `TryAcquire(Low)` path, not the normal scheduler's admission
ordering. Merely assigning it a low priority did not ensure that the
canonical BOARD inbox was empty, or make an already running owner safe
to interrupt.

The additional isolated correction treats normal heartbeat collection
and information gathering as ordinary background work:

- Legacy admission must first perform a fresh, scoped read-only BOARD
  discovery using the existing scheduler scan ownership. Ready or
  bounded pending BOARD work, unknown discovery results, a foreground
  waiter, scan invalidation, or ordinary actor-capacity refusal all
  defer the legacy worker before Task creation. Discovering work does
  not claim or acknowledge a message. The normal scheduler retains
  ownership and existing explicit critical-safety admission is unchanged.
- Only a collection owner explicitly supporting durable handoff is
  eligible for a cooperative stop notification. Gmail checks before
  the next independent message or provider page, after the prior
  message's existing durable receipt and publication reconciliation.
  X bookmarks check before a new export, after a completed pending
  export, and between imported records. Every completed staged record
  must pass exact readback before yielding. Neither a partial Gmail
  page nor a partial X import advances its source cursor. The owner
  finishes the current atomic unit, records the existing Task's
  truthful terminal status, and releases the reservation; the next
  higher-class runner does not overlap it.
- A deferred or safely yielded scheduled collection retries on the
  existing heartbeat tick, subject to the same fresh admission and
  existing single-flight collection slot. An explicit diary backfill
  preserves its original trigger. Ordinary provider or finalization
  failures are not mislabeled as a cooperative yield, and an unresolved
  terminal write continues down the existing reconciliation path.
  No new retry timer, provider replay, forced cancellation, or resource
  capacity change is introduced. Continuous higher-class work may
  legitimately defer ordinary collection.

Isolated tests cover startup BOARD discovery, foreground/scan races,
short BOARD retry hints, unknown discovery, ready work arriving during a
checkpointable owner, truthful terminal records, refusal before Task
creation, preserved Gmail message/diary publication receipts and cursor,
readback-verified X SQLite staged record identity and pending export
reuse, and successful once-only deferred continuation. The provider call
or indivisible external work already in progress is not canceled;
unsupported owners retain their existing safe completion behavior.
The new correction has not yet been deployed. Its production latency,
provider checkpoints and scheduler contention require an explicit new
live acceptance; the existing post-update measurement above applies
only to the explicit-order version that actually ran.
