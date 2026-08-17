# PROTOTYPE — RouterDC cache work model

Question: if the current RouterDC implementation keeps the complete `coding-auto` semantic history but
embeds stable conversation items once and batches only new items, how much
embedding work can it avoid compared with full re-encoding and the current
24 KiB chunk cache? This prototype measures encoded bytes, batches, cache hits,
and vector memory. It does not claim routing-quality equivalence; selection drift
must be measured against the frozen baseline with the real RouterDC encoder
before the single production implementation is updated.

Run:

```bash
rtk go run ./deploy/semantic-router/prototypes/routerdc-cache-demo
```
