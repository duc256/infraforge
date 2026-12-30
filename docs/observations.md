# Observations in a run directory

What the numbers in a run's diagnostics mean, and what they do not mean.

| File | Content |
| --- | --- |
| `result.json` | The measured report, following the shared contract |
| `idle.json` | Idle diagnostic, format `infraforge-idle-diagnostic-v1`. Not a measured report, and refused by `compare` |
| `diagnostics/observations.json` | `summary` (as in the result) and `raw`, format `infraforge-observation-raw-v1` |
| `diagnostics/attempts.csv.gz` | Only with `--keep-attempts`. Every request, including warmup: start and end in ns since the workload began, and outcome |

## Raw counters

All counters are cumulative. An interval value is the last reading minus the first.

### Containers: `raw.container_samples`, once per second and at both boundaries

| Field | Meaning |
| --- | --- |
| `read` | Docker engine's clock when it read the counters |
| `cpu_ns` | CPU time of **every process in the container**, including health-check processes and kernel work done on their behalf |
| `cpu_user_ns`, `cpu_kernel_ns` | Kernel's split of `cpu_ns` |
| `cfs_periods` | 100 ms quota periods **in which the container wanted CPU**. An idle container has none, so this is not elapsed time |
| `throttled_periods`, `throttled_ns` | Periods in which the quota ran out, and the time threads were held back, summed over CPUs |
| `memory_bytes` | Memory in use, excluding inactive page cache |
| `host_asked_ns`, `host_answered_ns` | Host monotonic clock around the read, since the monitor started |

### Services: `raw.boundaries[].services`, at both boundaries

The balancer's own values are at the top level, the API's under `apis`.

| Field | Meaning |
| --- | --- |
| `at` | The service's clock for this snapshot. Containers and the engine share one kernel clock |
| `process_cpu_ns` | CPU time of the **service process only**, read at the same moment as its counts. Excludes health-check processes |
| `forwarded` | Product requests assigned to a replica, counted when forwarding **starts** |
| `requests` | Product requests handled by the API, counted after the database answered, **before** the response is written |
| `handler` | Time inside the product handler. Excludes HTTP parsing before it and the final socket write after it |
| `db_acquire` | Time to get a pooled connection: waiting for one, plus a liveness ping if the connection was idle for over 1 s |
| `db_query` | **Elapsed** time from sending the query to scanning its row: client work, container network, PostgreSQL scheduling and execution. **Not PostgreSQL CPU time** |
| `db_empty_acquires` | Acquisitions that found no idle connection. Includes readiness checks |
| `db_pings` | Liveness pings: one extra round trip to the database each |
| `readiness_checks` | `/readyz` requests. Each one also runs one product query, which is not in `db_query` |
| `snapshots` | Reads of these counters, including the current one |

Durations are histograms with an exact `count` and `total_ns`; bucket bounds are in
`internal/telemetry`.

`raw.activity` subtracts the two snapshots. PostgreSQL executed
`product_queries + readiness_checks` queries plus `database_pings` empty ones.

### Client: `attempts.csv.gz`

Measured by the load generator on the host, from sending the request to having read
the body. With Docker Desktop it includes port forwarding, which runs outside every
measured container.

### Nesting

```text
client latency > balancer handler > API handler > db_acquire + db_query
```

Differences between levels are elapsed time that mixes network, scheduling, quota
throttling and unmeasured work. They are **not** CPU demand and not pure network
time.
