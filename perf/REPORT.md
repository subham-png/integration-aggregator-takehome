# Token retrieval: load test report

`make perf` runs [token-retrieval.js](token-retrieval.js) with k6 inside the cluster. Each
virtual caller requests a token with `GET /{provider}/{user}`, then polls
`GET /requests/{id}` every 10 ms until it has the token, and starts again. Each level runs
for 20 seconds. CI repeats this on every push and uploads its own report as `perf-report`.

- **Token** latency runs from sending the first request to having the token.
- **202** latency is the first response alone.

## Result

One replica, 8 workers, 1 CPU limit. The node was a single-node Kubernetes v1.37 (k3s) VM
with 2 CPUs, shared by the service, OpenBao, the OIDC provider and k6 itself.

| Concurrent callers | Tokens | Token p50 | Token p95 | Token max | 202 p50 | 202 p95 |
|---|---|---|---|---|---|---|
| 1 | 72/s | 15.0 ms | 18.0 ms | 23.0 ms | 1.9 ms | 4.0 ms |
| 10 | 366/s | 25.0 ms | 50.0 ms | 121.0 ms | 8.7 ms | 19.5 ms |
| 50 | 223/s | 220.0 ms | 348.0 ms | 617.0 ms | 35.5 ms | 70.3 ms |

No request failed or was lost.

## What it says

- With one caller, most of the 15 ms is the 10 ms poll interval, not work.
- Throughput peaks somewhere between 1 and 50 callers and is **lower at 50 than at 10**.
  Past saturation, callers that are still waiting keep polling, and those polls compete
  with token work for the same single Python process and the same 2 CPUs.
- The first fix would be fewer polls: let `GET /requests/{id}` wait briefly for the result
  (long polling), or have clients back off. More workers would not add CPU.

## Limits of this test

- k6 shares the node's CPUs with what it measures, so these are pessimistic numbers.
- All callers ask for the same user's token, and it is never close to expiry. The provider
  is therefore not contacted, and refresh latency is not measured.
