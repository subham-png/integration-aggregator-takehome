# Integration Aggregator

One internal service that other services ask for a user's OAuth access token. OpenBao and its
[oauthapp plugin](https://github.com/openbao/openbao-plugin-secrets-oauthapp) hold every secret
and do the OAuth. This service registers providers, drives consent, and serves tokens.

[Design](DESIGN.md) · [Load test report](perf/REPORT.md) · [Assignment](docs/ASSIGNMENT.md)

## Run it

You need Docker, minikube, kubectl, Helm, curl and openssl.

```sh
make up            # minikube, OpenBao with the plugin, and the service; safe to re-run
make smoke         # full flow against a local OIDC provider
make down          # delete it all
```

It uses its own minikube profile, `integration-aggregator`, and leaves other clusters alone.

### With real GitHub

1. [Create an OAuth app](https://github.com/settings/developers) with the callback URL
   `http://localhost:8080/callback`.
2. `cp .env.example .env` and fill in the client ID and secret.
3. Run `make port-forward` in one terminal and `make demo PROVIDER=github` in another. The demo
   needs Go 1.27 or later.

## API

| Endpoint | Behavior |
|---|---|
| `POST /providers` | Register a provider (201), or replace it to rotate a secret (200) |
| `POST /providers/{provider}/users/{user}/connect` | Returns `auth_url` and `state` |
| `GET /callback` | Where the provider sends the user back; completes the exchange |
| `GET /{provider}/{user}` | 202 with a `Location` to poll |
| `GET /requests/{id}` | `pending`, `done` with the token, or `failed` with a reason. 404 after 60 s |
| `GET /healthz`, `GET /readyz` | Liveness; readiness, including OpenBao |

```sh
curl -X POST localhost:8080/providers -H 'Content-Type: application/json' -d @provider.json
# {"name": "github", "client_id": "...", "client_secret": "..."}
# Generic OIDC: add "type": "oidc" and "issuer_url". Optional: "scopes".

curl -X POST localhost:8080/providers/github/users/alice/connect   # open auth_url in a browser
curl -i localhost:8080/github/alice                                # 202, Location: /requests/...
curl localhost:8080/requests/<id>
```

## Layout

| Path | Contents |
|---|---|
| `cmd/aggregator/` | The service's entry point |
| `internal/` | The service. Start with `api`, then `tokenrequest` and `openbao` |
| `cmd/smoke/`, `cmd/demo/` | The in-cluster end-to-end test, and the real-provider walkthrough |
| `charts/integration-aggregator/` | Helm chart |
| `deploy/openbao/` | OpenBao image, chart values, policy and pinned versions |
| `scripts/` | What the Makefile runs |
| `perf/` | k6 script and report |

## Development

```sh
make lint test   # needs Go 1.27 or later
```

CI runs these, then `make up` twice, the smoke test and the load test on a fresh minikube. On the
default branch it then publishes the image and chart to ghcr.io. To deploy the published build:

```sh
IMAGE_REPOSITORY=ghcr.io/<owner>/integration-aggregator IMAGE_TAG=<commit sha> \
CHART=oci://ghcr.io/<owner>/charts/integration-aggregator CHART_VERSION=0.1.0-g<first 12 of sha> \
make up
```
