# Design

## Architecture

```
caller ──HTTP──> aggregator (1 replica, Go) ──HTTP──> OpenBao + oauthapp plugin ──> provider
                 ├─ routes: validate, enqueue, answer
                 └─ 8 worker goroutines: read tokens from OpenBao
```

The service implements no OAuth. It asks the plugin for the authorization URL, hands it the
code from `/callback`, and reads the credential back. The plugin exchanges, stores and
refreshes tokens.

| Where | What | Why |
|---|---|---|
| OpenBao | Client secrets, access and refresh tokens | The only place built to hold secrets |
| Service memory | Provider names, types and scopes; OAuth `state` values (10 min, single use); async requests, with the token once fetched (60 s) | Short-lived or cheap to recreate |
| Kubernetes Secret | OpenBao's dev root token, random per cluster | Used only by setup, inside the OpenBao pod |

## Decisions

- **Async requests.** `GET /{provider}/{user}` puts a request on a buffered channel and returns
  202. Each ID is sent once and received by one worker, so nothing is fulfilled twice. A full
  queue answers 503 instead of accepting work it might drop. Workers retry when OpenBao is
  unavailable. Any other error fails that one request.
- **Standard library only.** The service has no Go dependencies: `net/http` covers routing and
  the OpenBao client, and `testing/synctest` tests timeouts and retries without real waiting.
- **OpenBao login.** The pod uses Kubernetes auth with a token valid only for OpenBao, so
  there is no OpenBao credential to distribute. [Its policy](deploy/openbao/policy.hcl) allows
  writing servers, creating authorization URLs, and writing and reading credentials. It cannot
  list, delete, or read server configs.
- **Credential names** are `{provider}_{user}`. Provider names may not contain `_`, so two
  different pairs can never map to the same credential.
- **Leaks closed on purpose.** Logs contain the route pattern and never the URL, which would hold
  the OAuth code and state, or a request ID. JSON decoding errors are replaced, because they could
  quote a client secret. OpenBao error bodies are never logged or returned. `make smoke` searches
  the service and OpenBao logs for secrets after every run.
- **Second provider.** CI uses navikt/mock-oauth2-server through the same `POST /providers`.
  `github`, `google`, `gitlab` and any `oidc` issuer are supported.

## What breaks with more than one replica

Requests are balanced across pods but state is not shared. A callback can reach a pod that never
issued its `state` (400), a poll can reach a pod that does not know the request (404), and a
provider is registered only on the pod that handled the call (404). For the same reason the
Deployment uses `Recreate`, and a restart loses pending requests and registrations. Tokens
survive in OpenBao: register the provider again and they are readable.

The fix is shared state. I would put `state` values and request status in Redis with TTLs, use a
Redis stream with a consumer group as the queue, and load providers from OpenBao. Request records
would hold no token: the poll would read it from OpenBao, so Redis never stores one.

## What I would change for production

- **OpenBao out of dev mode.** Dev mode skips persistence (a pod restart loses every token),
  unsealing and TLS, and prints its root token to its own log. Production needs Raft storage with
  three nodes, auto-unseal, TLS, an audit device, and a revoked root token.
- **Authenticate callers.** The assignment defines no caller identity, so anyone who can reach the
  service can request any user's token. I would require a service identity (mTLS or workload
  tokens), restrict which callers may use which providers, and add a NetworkPolicy.
- **Bind consent to the browser** with a cookie, so a connect link sent to someone else cannot
  attach that person's account to the wrong user.
- **Metrics:** queue depth, time to fulfil, and OpenBao errors.
