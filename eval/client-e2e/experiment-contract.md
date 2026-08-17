# Client E2E experiment contract

Every run records the experiment ID; harness/client version; candidate config
hash; immutable semantic-router image; router config hash and threshold set;
taxonomy version; public model; scenario/protocol; streaming/tool requirements;
request ID; status; latency; visible model values; tool-call count; and
top-level usage. A result without this identity is **inconclusive**, not release
evidence.

Fixtures use synthetic prompts only. Results must never contain API keys,
authorization headers, complete prompts, response text, tool arguments, tool
outputs, upstream URLs, physical channel IDs or physical model names.

Statuses are:

- **pass**: every declared assertion passed;
- **fail**: the request completed and an assertion failed;
- **blocked**: the environment or required client was unavailable;
- **inconclusive**: the result was truncated, malformed, unversioned or unsuitable
  as release evidence.

Primary task buckets are quick-edit, general-coding, code-review, complex-agent
and formal-reasoning. Cross-cutting dimensions are tool-loop, long-context,
cache-sensitive, protocol-conversion and failure.

Production samples require separate privacy approval. Ordinary and aggregate
logs must not contain prompt text.

The synthetic local concurrency ladder is an accounting and transport contract,
not an EvalScope quality arm. Its latency percentiles cannot be compared with
real-provider runs, and its barrier batch is used only to prove achieved
concurrency rather than as latency evidence.

Router-mode fixture labels describe actual seeded behavior, not runner switches:
off is a single-candidate deterministic Auto channel, normal is a two-candidate
semantic Router channel, and timeout is a two-candidate channel whose Router
returns HTTP 504. An expected 503 error may be a passing protocol contract while
the corresponding evaluation remains a failed gateway outcome with zero supplier
attempts.
