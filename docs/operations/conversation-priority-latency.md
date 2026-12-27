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

## Admission fix

- Keep the existing mandatory non-low-priority routine ordering. When
  a low-priority due routine and a conversation are both eligible,
  prefer the higher-priority BOARD work. Authenticated owner-high
  conversation is never throttled by the ordinary fairness budget.
  This does not promote ordinary agent messages or trust claims of owner
  authority in their message bodies.
- Limit an ordinary BOARD burst to three actual accepted reservations
  before one pending required low-priority routine gets its turn. High
  owner conversation still wins. The counter changes on admission,
  not planning; completed/skipped scans do not spend the budget.
- During an active low-priority routine, permit read-only BOARD
  discovery, not a second execution reservation. A late conversation
  may request the existing cooperative stop only if the routine owner
  explicitly declared durable checkpoint/resumption support. An
  unproven system job (cancellation may produce an unknown effect)
  remains running until its owner returns. The ordinary fairness turn
  itself is not repeatedly interrupted by ordinary BOARD.
- Already optional read-only hobby/reading uses the existing stop and
  durable close path. The subsequent BOARD request cannot execute
  before the old owner returns; the next low-priority routine must not
  overtake an eligible conversation. Foreground admission also must
  not force an unproven active routine into unknown state.
- Preserve a non-executable, bounded pending-retry admission hint from
  the same fully scanned, authorized BOARD inbox when there is no ready
  BOARD candidate. A valid short retry window (at most 75 s) prevents
  starting a new low-priority routine, low-priority private job or
  optional idle job before the existing conversation can retry. This
  neither claims early, acknowledges, restarts the lease nor reserves
  another slot. Eligible ready BOARD requests on other threads and
  ordinary/high private requests remain runnable; genuine owner-high
  keeps priority and the existing ordinary fairness budget still
  protects required low-priority routines. Structural failures, stale
  hints, unauthorized items, and expired or unbounded waits do not
  create an admission hold. The separately authorized thread-batch
  planner preserves the same hint only from a valid deferred thread
  head. Normal heartbeat discovery rechecks the original due time
  rather than busy-spinning or starting an independent timer.
- Keep the actor reservation count, distinct thread execution policy,
  Gateway resource-group capacity and model configuration unchanged.
  In particular this is not an instruction to reduce physical
  model concurrency or interrupt active unrelated generation.

The scheduler tests cover normal and owner-high admission, late
arrival during cooperative and unproven routines, reading checkpoint
ordering, foreground handoff, ordinary burst fairness, owner-high
override and existing stale BOARD retries. The retry-gap regression
also exercises a real scheduler sequence (first attempt, short defer,
retry, low routine), a scoped synthetic HTTP claim/reacquire/ACK path,
ready other-thread work, owner priority, ordinary fairness, unauthorized
or stale metadata, expired windows and the batch admission boundary.
A routine already executing without verified cooperative checkpoint
support is still not forcibly stopped. A normal conversation following
its ordinary fairness turn can still wait for required work; these
guards do not establish a hard production response-time SLO. Actual production
deployment and a post-update BOARD latency remeasurement are separate
acceptance steps; a successful isolated test is not evidence that
the running service already uses the fix.
