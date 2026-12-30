# Architecture

How InfraForge works inside, and the decisions behind it.

## Stages of a run

```text
validate -> plan -> preflight -> images -> provision -> warmup -> measure -> drain
         -> verify services -> diagnostics -> cleanup -> report
              (resources are observed during measure)
```

| Package | Responsibility |
| --- | --- |
| `internal/contract`, `internal/experiment` | Strict JSON, shared schemas, semantic rules |
| `internal/planner` | Experiment to explicit plan, with safety limits (no I/O) |
| `internal/compose` | Plan to Docker Compose document (no I/O) |
| `internal/orchestrator` | Run lifecycle, cancellation, cleanup, recovery |
| `assets.go`, `internal/assets` | Source of the measured services, embedded in the executable |
| `internal/docker` | The only code that calls the Docker CLI |
| `internal/benchmark` | Closed-loop load engine and metrics |
| `internal/clock`, `internal/httpx`, `internal/hostinfo` | Precise clock, no-retry transport, host facts |
| `internal/telemetry`, `internal/monitor` | Service counters; resource observation during the window |
| `internal/series`, `internal/compare` | Repeated runs; comparison of two results |
| `internal/report` | Result document, invariants, atomic writes |
| `internal/reference`, `cmd/catalog-api`, `cmd/load-balancer` | The measured services |
| `contracts` | Shared schemas, semantics and fixtures |
| `test/smoke` | Tests with a real Docker engine |
| `tools/package` | Builds the distribution archives |

Decisions worth knowing:

- **Isolation.** Each run is its own Compose project. Only the balancer is
  published, on `127.0.0.1` with a dynamic port. The database network is internal.
  Cleanup selects by the exact project label and never prunes.
- **No hidden retries.** Go's HTTP client silently repeats a GET when a reused
  connection fails. The load engine and the balancer both prevent this.
- **Clock.** Go's clock can move in steps of about 0.5 ms on Windows, so latencies
  use the Windows performance counter.
- **A dead service fails the run.** If a container exits or runs out of memory
  during the measurement, the declared architecture was not what was measured.
- **Health is checked live after the load.** The whole stack must answer a
  readiness request within 10 s. A temporary failure becomes a warning in the
  result; no recovery fails the run. Docker's own health status is refreshed only
  every 30 s, so a stale `unhealthy` is a warning.
- **Least privilege.** The API uses the database role `catalog_app`, which can only
  read the `products` table.
- **Self-contained.** The executable carries the source of the measured services.
  Docker builds it from a temporary folder inside the run directory. The source's
  hash is in `infraforge version` and in every result (`reference_assets`). See
  [distribution.md](distribution.md).
- **Images stay.** `infraforge/catalog-api:dev`, `infraforge/load-balancer:dev`
  and the base images are kept as a cache. Rebuilding after a source change can
  leave the previous image untagged.
