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
| 1 | 104/s | 11.0 ms | 13.0 ms | 35.0 ms | 0.3 ms | 1.8 ms |
| 10 | 727/s | 13.0 ms | 20.0 ms | 71.0 ms | 0.8 ms | 5.7 ms |
| 50 | 1069/s | 44.0 ms | 82.0 ms | 229.0 ms | 8.3 ms | 28.2 ms |

No request failed or was lost.

## What it says

- With one caller, most of the 11 ms is the 10 ms poll interval, not work.
- From 10 to 50 callers, throughput grows by about half while p50 more than triples. The test is
  reaching the limit of this machine, so extra callers mostly add waiting.
- The first improvement would be fewer polls: let `GET /requests/{id}` wait briefly for the result
  (long polling), or have clients back off.

## Limits of this test

- k6 shares the node's CPUs with what it measures, so these are pessimistic numbers.
- All callers ask for the same user's token, and it is never close to expiry. The provider
  is therefore not contacted, and refresh latency is not measured.
