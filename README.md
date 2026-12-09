# rpc-gateway

[![ci](https://github.com/Jayanth1308/rpc-gateway/actions/workflows/ci.yml/badge.svg)](https://github.com/Jayanth1308/rpc-gateway/actions/workflows/ci.yml)
![go](https://img.shields.io/badge/go-1.27-00ADD8)
[![license](https://img.shields.io/badge/license-MIT-green)](LICENSE)

A small Go gateway that sits in front of several blockchain JSON-RPC providers.
It sends each request to a provider that is up and close to the chain head,
and it takes a provider out of rotation when it falls behind or starts failing.

Most dapps and backends hard-code one RPC URL. When that provider has an
outage or stalls a few blocks behind, users see failed calls or stale
balances, and someone has to change the URL by hand. This gateway makes that
switch automatically and shows why it happened.

```
                     ┌──────────────── rpc-gateway ────────────────┐
 client ── POST ───▶ │ /ethereum ─▶ pick fastest healthy provider  │ ──▶ provider A
   /ethereum         │              retry reads on the next one     │ ──▶ provider B
                     │                                              │ ──▶ provider C
                     │ health checker (per chain, every interval):  │
                     │   eth_blockNumber on every provider          │
                     │   lag = best head − provider head            │
                     │   out of rotation if error or lag > budget   │
                     └──── /metrics  /status  /healthz  /readyz ────┘
```

## What it does

- **Lag-aware health checks.** Every provider is asked for `eth_blockNumber`
  on an interval. A provider is unhealthy if the call fails or its head is more
  than `max_head_lag_blocks` behind the best provider. The budget is set per
  chain because block times differ: 3 blocks is about 36 s on Ethereum, while
  Arbitrum needs about 120 blocks for the same 30 s.
- **No flapping.** A provider leaves rotation only after `fail_threshold`
  bad checks in a row and comes back only after `recover_threshold` good ones.
- **Safe retries.** Reads such as `eth_call` and `eth_getBalance` are retried
  on the next healthy provider after a 5xx, 429 or timeout.
  `eth_sendRawTransaction` and filter or subscription calls go to exactly one
  provider and are never retried: a timeout does not mean the transaction was
  not broadcast, and sending it twice can double-submit it. A batch is retried
  only if every call in it is safe.
- **JSON-RPC errors pass through.** A `200` with an `error` body (for example
  a revert) is the provider's answer. It is returned as-is, not retried.
- **Observable.** Prometheus metrics per chain and provider, a `/status`
  endpoint showing each provider's head, lag and last error, and an
  `X-Upstream` response header naming the provider that answered.

## Run it

```bash
make run    # builds and starts with examples/config.yaml

curl -s localhost:8545/ethereum -H 'content-type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}'

curl -s localhost:8545/status | jq
```

During a test run against public providers, one Ethereum provider started
returning HTTP 525. The gateway took it out of rotation and served traffic
from the other one, and `/status` showed the reason:

```json
"ethereum": [
  {"name": "publicnode", "healthy": true,  "head": 26591814, "lag": 0},
  {"name": "llamarpc",   "healthy": false, "head": 0, "last_error": "http 525"}
]
```

## Configuration

```yaml
chains:
  - name: ethereum              # served at POST /ethereum
    request_timeout: 10s
    max_attempts: 2             # 1 try + 1 retry for reads
    health:
      interval: 5s
      timeout: 2s
      max_head_lag_blocks: 3
      fail_threshold: 2
      recover_threshold: 2
    upstreams:
      - name: alchemy
        url: https://eth-mainnet.g.alchemy.com/v2/${ALCHEMY_KEY}
      - name: publicnode
        url: https://ethereum-rpc.publicnode.com
```

`${VAR}` is read from the environment, so provider API keys can come from a
Kubernetes Secret instead of the config file. The config is checked at
startup and every problem is reported at once. See
[examples/config.yaml](examples/config.yaml) for a two-chain example.

## Endpoints

| Port | Path | Purpose |
|---|---|---|
| 8545 | `POST /<chain>` | JSON-RPC proxy |
| 8545 | `GET /healthz` | Liveness: the process is up |
| 8545 | `GET /readyz` | Readiness: every chain has at least one healthy provider |
| 8545 | `GET /status` | Head, lag, latency and last error for every provider |
| 9090 | `GET /metrics` | Prometheus metrics |

## Metrics and alerts

| Metric | Labels |
|---|---|
| `rpcgw_requests_total` | chain, upstream, outcome |
| `rpcgw_upstream_request_duration_seconds` | chain, upstream |
| `rpcgw_retries_total` | chain |
| `rpcgw_upstream_healthy` | chain, upstream |
| `rpcgw_upstream_head_block` | chain, upstream |
| `rpcgw_upstream_head_lag_blocks` | chain, upstream |
| `rpcgw_chain_healthy_upstreams` | chain |

[deploy/prometheus/alerts.yaml](deploy/prometheus/alerts.yaml) has the alert
rules:

- **Page** when a chain has no healthy provider.
- **Ticket** when a chain has been down to one provider for 15 minutes, when a
  provider has been out of rotation for 10 minutes, or when retries exceed 5%.

## Deploy on Kubernetes

```bash
kubectl create secret generic rpc-keys --from-literal=ALCHEMY_KEY=...
helm install rpc-gateway deploy/helm/rpc-gateway --set existingSecret=rpc-keys
```

The chart sets up:

- 2 replicas and a PodDisruptionBudget.
- A non-root, read-only container.
- A config checksum annotation, so a config change rolls the pods.
- An optional ServiceMonitor.

The readiness probe uses `/readyz`, so a pod whose providers are all down
stops receiving traffic.

## Tests

```bash
make test   # go test -race ./...
```

The tests start fake RPC nodes with `httptest` whose head block and failures
can be controlled. They cover:

- A lagging provider is removed only after the fail threshold and comes back
  after the recover threshold.
- Lag inside the budget is tolerated.
- A failing provider is out of rotation from the first check.
- A read is retried on the next provider.
- `eth_sendRawTransaction` reaches exactly one provider even when it fails.
- The gateway returns 503 when nothing is healthy.
- A batch is retryable only if every call in it is.
- Config validation reports every error at once.

CI runs gofmt, vet, the race-enabled tests and a Helm lint/template check. It
then builds the image and pushes it to GHCR on `main`.

## Not done yet

- WebSocket (`eth_subscribe`) proxying. Only HTTP JSON-RPC is supported.
- Routing by method cost or per-provider rate limits.
- Caching of immutable responses, such as blocks by hash.

## License

MIT
