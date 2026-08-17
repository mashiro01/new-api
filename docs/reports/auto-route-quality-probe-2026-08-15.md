# Auto route quality probe — 2026-08-15

## Conclusion

The EvalScope-to-RouterDC quality loop now works end to end, but the current
Claude subscription source cannot yet participate in the commercial virtual
model contract. It ignores an explicit one-token output limit. DeepSeek honors
the same request.

This is a provider/protocol conformance failure, not evidence that RouterDC's
semantic choice was good or bad. Routing quality must only be scored after the
selected candidate produces a contract-valid response.

## End-to-end proof

One HumanEval sample was executed against all four fixed candidates and the
`coding-auto` virtual model through EvalScope 1.8.0. Every arm passed that one
sample, so the acceptable set contained all four candidates. RouterDC selected
`opus46` in 860 ms.

The route was deliberately sent with `max_tokens=1`. The selected response
reported 87 completion tokens, so the evaluator correctly classified it as
`output_limit_violation` and did not manufacture a routing hit or regret value.
This single sample proves the measurement pipeline; it is too small to support
a routing-quality conclusion.

## Reproduction matrix

The same non-streaming request was then sent directly through new-api to each
physical model with `max_tokens=1`:

| Candidate | Reported output tokens | Contract result |
| --- | ---: | --- |
| `claude-opus-4-8` | 15 | fail |
| `claude-sonnet-5` | 15 | fail |
| `claude-opus-4-6` | 15 | fail |
| `deepseek-v4-flash` | 1 | pass |

Sending the native Anthropic request directly to the Claude subscription source
also returned 15 output tokens and thinking content. That isolates the remaining
failure to the source: new-api did not add the thinking request in this case.

## Fixes made

- The OpenAI-to-Anthropic converter and native Anthropic relay no longer raise
  an explicit small output limit to 1280 merely to enable the implicit
  `-thinking` adapter. An explicit positive client limit remains unchanged.
- The required `max_output_control` model-profile probe now actually sends a
  one-token limit and verifies normalized OpenAI or Anthropic usage. Previously
  the probe name existed, but it sent 64 tokens and asserted nothing.
- A violating source therefore fails profile qualification instead of being
  advertised as eligible for the virtual model.
- The quality report treats output-limit violations as unscored routes rather
  than silently counting them as semantic-routing misses.

## Next gate

The request eligibility boundary is now carried into Semantic Router before
selection. new-api sends the candidate IDs that survived profile, protocol,
health, capacity, and contract checks; RouterDC intersects its recipe modelRefs
with that set before inference. An Auto request with a missing, malformed, or
disjoint set fails with 503 instead of falling back to a configured default.

A live isolated data-plane probe verified all three paths:

- allowing only `deepseekv4-flash` selected it with the `single` algorithm;
- allowing `sonnet5,deepseekv4-flash` ran RouterDC and selected `sonnet5`;
- sending the Auto control marker without an eligible set returned 503 and did
  not dispatch a model.

This means a temporarily unhealthy or incompatible source can remain configured
without being selected for requests it cannot serve. Auto configuration follows
the ordinary channel workflow: administrators select existing channel/model
pairs, save, and use the standard channel test. Capability checks, runtime health,
latency evidence, and candidate exclusion are backend responsibilities; there is
no separate profile, approval, or activation workflow.

After all selected candidates pass the shared channel and protocol checks, run the 20-sample
HumanEval smoke matrix, export measured acceptable sets, replay the same inputs
through RouterDC, and report acceptable-set hit rate, regret, route latency,
end-to-end latency, and per-candidate distribution.
