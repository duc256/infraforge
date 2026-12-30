# Engineering summary

What was learned while building InfraForge 1.0.0. All numbers are real measurements
with the built-in reference application. The raw reports are not published.

## Conditions

- One Windows 11 desktop computer, 20 logical CPUs, 32 GB of memory, Docker Desktop.
- The load generator ran on the same computer as the services.
- Development builds before 1.0.0. The reference service images of the held-out
  runs are the same as those version 1.0.0 builds.
- Limits: balancer 250m CPU, each API replica 1000m, PostgreSQL 2000m.

"250m" means a quarter of one CPU.

## Held-out evaluation

20 runs in an order fixed in advance, five per row, 30 s measured each. Medians.

| Users, think time | Replicas | Requests/s | p95 | Balancer CPU quota used |
| --- | --- | --- | --- | --- |
| 75, 100 ms | 1 | 717 | 8.0 ms | 36% |
| 75, 100 ms | 3 | 716 | 7.6 ms | 36% |
| 150, 50 ms | 1 | 2,268 | 48.0 ms | 98% |
| 150, 50 ms | 3 | 2,229 | 49.0 ms | 98% |

None of the 890,952 measured requests failed.

- **Light load is limited by the workload.** 75 users who wait 100 ms after each
  answer cannot send more than 750 requests/s, whatever the architecture.
- **Heavy load is limited by the balancer.** It used almost its whole CPU quota.
  A single API used about 19% of its quota, each of three about 10%, and PostgreSQL
  11-12%. Replicas add capacity behind the bottleneck, so they did not help.

## Other observations

- With no think time, throughput ended between 1,900 and 2,500 requests/s in every
  tested variant with a connection pool of ten.
- The same saturated configuration gave between 1,916 and 2,501 requests/s at
  different times. Substantial throughput variation was observed between repetitions
  of the same configuration. Repeat experiments and report their variability before
  interpreting differences. These observations do not establish a universal
  percentage threshold.
- With a pool of one database connection, requests waited 11 ms for it on average,
  compared with about 0.8 ms with ten. Median throughput was 1,859 requests/s.
- 500 users with 500 ms think time: 991 and 994 requests/s in two runs, and no failure
  among 59,563 requests. These users cannot send more than 1,000 requests/s, so this
  shows that the tool handles 500 users, not how much the architecture can carry.

## What this does not show

- Production capacity, or the behavior of any other application.
- A general rule about replicas. With a larger balancer, or a slower API, the
  bottleneck would be elsewhere.
- Statistical significance. Each case has few runs, all on one computer.
