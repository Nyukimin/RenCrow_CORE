# Conversation priority and low-priority routine admission

## Measured distinction

A single short BOARD request addressed to one local agent was stored
successfully, but was still unread and unclaimed more than 11 minutes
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
- Keep the actor reservation count, distinct thread execution policy,
  Gateway resource-group capacity and model configuration unchanged.
  In particular this is not an instruction to reduce physical
  model concurrency or interrupt active unrelated generation.

The scheduler tests cover normal and owner-high admission, late
arrival during cooperative and unproven routines, reading checkpoint
ordering, foreground handoff, ordinary burst fairness, owner-high
override and existing stale BOARD retries. Actual production
deployment and a post-update BOARD latency remeasurement are separate
acceptance steps; a successful isolated test is not evidence that
the running service already uses the fix.
