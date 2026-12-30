# InfraForge 1.0.0

The first public version of InfraForge, a command line tool that turns a JSON
experiment into a real local architecture, measures it under load and removes it
again.

## What it does

- **Infrastructure execution.** Starts a load balancer, 1-6 API replicas and
  PostgreSQL in isolated Docker containers with exact CPU and memory limits.
- **Reference service.** A synthetic, read-only product catalog written in Go. It
  reads products by primary key through a connection pool of configurable size.
- **PostgreSQL.** A new, deterministically filled database for every run.
- **Replicas and load balancing.** Round-robin distribution without hidden retries.
- **Bounded workload.** A closed workload of up to 500 users with warmup, think time,
  timeouts and a repeatable product sequence.
- **Observability.** CPU, throttling, memory, requests per replica, waiting for
  database connections and query time during the measured window.
- **Reporting.** Throughput, nearest-rank p50, p95 and p99 latency, error rate and
  pass or fail against your criteria, in a JSON report checked against a schema.
- **Repetition and comparison.** `repeat` summarizes 2-20 isolated runs. `compare`
  lists what changed between two results and what limits the conclusion.
- **Cancellation and cleanup.** Ctrl+C removes what the run created. `cleanup`
  recovers a run whose process or Docker engine died.
- **Standalone distribution.** One executable. Docker is the only requirement.
- **Shared experiment format.** ArchLab, a separate performance simulator, uses the
  same experiment and result files.

## Platforms

| Platform | Status |
| --- | --- |
| Windows 11 with Docker Desktop, amd64 | Primary tested platform |
| Linux, amd64 | Experimental. Tested only in containers on a Windows computer, never on a separate Linux machine |

Tested with Docker Engine 29.10.2 and Docker Compose 5.8.1. Compose 2.24 or newer is
accepted, but other versions are untested.

## Experimental findings

From development builds on one Windows 11 computer. Conditions and numbers are in
the [engineering summary](docs/engineering-summary.md) of the source distribution.

- Under light load, the users' pauses between requests set the throughput. More
  replicas made almost no difference to it.
- Under heavy load, the load balancer's fixed 250m CPU quota was reached first. Three
  replicas then did not give more throughput than one.
- 500 users with 500 ms think time completed without a failed request. This is the
  largest user count InfraForge accepts, not a capacity limit of the architecture.

These findings describe this reference application on that computer. They do not
predict production capacity or how other applications scale.

## Known limitations

- Only the built-in reference application can be measured. There is no support for
  your own applications, caches such as Redis, Kubernetes or remote hosts.
- The load generator shares the computer with the measured services.
- Results of single runs vary substantially under saturation. Repeat experiments and
  report their variability.
- The first run needs internet access.
- Closing the Windows console window during a run may leave containers behind.
  `infraforge cleanup` removes them.
- The executables are not signed.

## Verify a download

`SHA256SUMS.txt` lists the checksum of every archive. In Windows CMD:

```bat
certutil -hashfile infraforge-1.0.0-windows-amd64.zip SHA256
```
