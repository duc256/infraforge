# InfraForge

InfraForge answers questions like *"What happens to latency if I add two API
replicas?"* by measuring instead of guessing. You describe a small web architecture
and a workload in a JSON file. InfraForge starts it in Docker on your computer,
measures it under load, removes it again and writes a report.

It is for developers and students who want to see how CPU limits, replicas,
connection pools and load interact, with real containers and a real database.

It is **not** a load tester for your own application and does not predict production
capacity. It measures one built-in reference application.

Version 1.0.0. [Release notes](RELEASE-NOTES.md) | [MIT License](LICENSE)

## Architecture

```text
 your computer                    Docker, one isolated project per run
+------------------+             +------------------------------------------+
|  infraforge      |  127.0.0.1  |  +----------+     +-------+     +------+ |
|  load generator -+-------------+->| load     |---->| api-1 |---->| Post-| |
|  1-500 users     | random port |  | balancer |---->| ...   |---->| greSQL |
|                  |             |  | (250m)   |---->| api-6 |---->|      | |
|  report (JSON)   |             |  +----------+     +-------+     +------+ |
+------------------+             +------------------------------------------+
```

- **Load balancer:** round robin, fixed at 250m CPU (a quarter of one CPU) and
  128 MiB of memory.
- **API:** 1-6 replicas of a product catalog. You choose CPU, memory and the size
  of the database connection pool.
- **PostgreSQL:** you choose CPU, memory and the connection limit. Every run gets a
  new database filled with the same data.

## Requirements

| | |
| --- | --- |
| Docker | Linux containers and Docker Compose 2.24 or newer. On Windows, Docker Desktop includes both. Tested with Engine 29.10.2 and Compose 5.8.1 |
| Capacity | The smallest examples need about 4 CPUs and 3.5 GB of memory in Docker |
| Disk | About 1 GB for Docker images |
| Internet | Only for the first run. It downloads the PostgreSQL and Go images and a few Go modules |

You do not need Go, Git or this source code to use a downloaded executable.

| Platform | Status |
| --- | --- |
| Windows 11, Docker Desktop, amd64 | Primary tested platform |
| Linux, amd64 | Experimental. Tested only in containers, never on a separate Linux machine |

## Install

1. Download `infraforge-1.0.0-windows-amd64.zip` and `SHA256SUMS.txt` from this
   project's GitHub release.
2. Compare the checksum. It must equal the line for this file in `SHA256SUMS.txt`:

   ```bat
   certutil -hashfile infraforge-1.0.0-windows-amd64.zip SHA256
   ```

3. Extract it to any folder and go there:

   ```bat
   tar -xf infraforge-1.0.0-windows-amd64.zip
   cd infraforge-1.0.0-windows-amd64
   ```

There is no installer. Delete the folder to uninstall.

The executable is not signed, so Windows may show a warning about an unknown
publisher. The checksum shows whether your file is the published one. Leave your
antivirus and Windows protections on. If they block the file, you can
[build it from source](#build-from-source).

On Linux, use the `.tar.gz` archive, `./infraforge` and forward slashes.

## First experiment

Start Docker Desktop, then run these commands in Windows CMD:

```bat
infraforge.exe doctor
infraforge.exe validate examples\smoke.json
infraforge.exe plan examples\smoke.json
infraforge.exe run examples\smoke.json
```

- `doctor` checks Docker and shows its capacity.
- `validate` checks the file without starting anything.
- `plan` shows which containers would start and with which limits.
- `run` performs the experiment. The first one can take a few minutes, because
  Docker downloads images and builds the two services. This one then takes less than
  half a minute.

Success looks like this at the end:

```text
Outcome: COMPLETED: success criteria met
```

The report is `runs\<run-id>\result.json`. To confirm that nothing is left in
Docker, this list must be empty:

```bat
docker ps -a --filter "name=infraforge-"
```

### Examples

| File | Workload | Measures for |
| --- | --- | --- |
| `examples/smoke.json` | 4 users. Does everything work? | 5 s |
| `examples/baseline.json` | 100 users, one API replica | 60 s |
| `examples/three-replicas.json` | The same with three replicas | 60 s |
| `examples/max-users.json` | 500 users, the most InfraForge accepts | 30 s |

Copy one and edit it for your own experiment. The format is defined in
[contracts/experiment.schema.json](contracts/experiment.schema.json).

## Understand the result

This is a real result of `baseline.json` on the development computer, shortened:

```text
Measured over 60 s:
  Throughput  967.17 successful requests/s (required >= 200)
  Latency     p50 2.14 ms, p95 6.25 ms, p99 10.23 ms (required p95 <= 250 ms)
  Errors      0.00 % (required <= 1 %)

  SERVICE   CPU OF QUOTA  MAX      THROTTLED
  api-1     9.34 %        12.59 %  0.00 % of periods
  balancer  49.81 %       62.02 %  0.33 % of periods
  db        4.43 %        6.14 %   0.00 % of periods
```

- **p95 latency** of 6.25 ms: 95% of the requests were at least this fast.
- **CPU of quota** close to 100% with many throttled periods means this service is
  the bottleneck. Here none is.
- **Users set the pace here.** 100 users who wait 100 ms between requests cannot send
  more than 1,000 requests/s. To find a limit, use more users or less think time.
- **Success criteria** are the targets in your file. Missing them is a valid result.

A run ends in one of these ways:

| Last lines | Exit code | Meaning |
| --- | --- | --- |
| `COMPLETED: success criteria met` | 0 | Valid measurement |
| `COMPLETED: success criteria NOT met` | 0 | Valid measurement; the architecture missed your targets |
| `FAILED EXECUTION: no metrics were reported` | 1 | Something broke. See `error:` and the run's `diagnostics` folder |
| `FAILED EXECUTION: cleanup failed` | 1 | Containers may remain. Run `cleanup` |
| `CANCELLED` | 130 | You stopped it |
| only `error:` | 2 | The command or the file is invalid |

A run directory also contains the plan, the Compose file, service logs and raw
observations. [docs/observations.md](docs/observations.md) defines every value.

## Repeat and compare

One run is not enough to judge a change, because results vary. Repeat each
experiment, then compare two runs:

```bat
infraforge.exe repeat examples\baseline.json --count 5
infraforge.exe repeat examples\three-replicas.json --count 5
infraforge.exe compare runs\<series-a>\<run-a>\result.json runs\<series-b>\<run-b>\result.json
```

`repeat` performs separate runs, each with new containers and a new database, and
writes the median, range and standard deviation to `series.json`. `compare` lists
what changed in the configuration and the environment. It marks a comparison
`INCOMPATIBLE` if the services did not really have comparable limits. It never claims
statistical significance.

## Cancel, clean up and recover

Press **Ctrl+C once** and wait. InfraForge removes what the run created.

If the computer switched off, the window was closed or Docker stopped during a run,
containers may remain. Remove them with the run's folder:

```bat
infraforge.exe cleanup runs\<run-id>
```

It removes only this run's containers, networks and volumes, refuses a run that is
still active and never touches other Docker resources.

InfraForge keeps its images as a cache. To free the space:

```bat
docker image rm infraforge/catalog-api:dev infraforge/load-balancer:dev
```

## Commands

| Command | Purpose | Needs Docker |
| --- | --- | --- |
| `doctor` | Check Docker, Compose and capacity | yes |
| `validate <file>` | Check an experiment | no |
| `plan <file> [--json]` | Show what a run would start | no |
| `run <file>` | Start, measure, clean up and report | yes |
| `repeat <file> [--count <n>]` | 2-20 separate runs and their variation | yes |
| `compare <a.json> <b.json> [--json]` | Compare two completed results | no |
| `observe-idle <file>` | Diagnostic: observe the services without traffic | yes |
| `cleanup <run-dir>` | Remove what an interrupted run left behind | yes |
| `version` | Show the version and build origin | no |

`infraforge help <command>` lists every option.

## Limits

These bounds protect your computer and cannot be raised:

| | At most |
| --- | --- |
| Users | 500 |
| CPU and memory of all services together | 6 CPUs and 8192 MiB |
| Requests per run, including warmup | 250,000 (the run is aborted) |
| Measured time, warmup | 120 s, 60 s |

A run also needs 500m CPU and 512 MiB more in Docker than its services.

## Privacy and security

- Everything runs on your computer. InfraForge sends no telemetry. Only Docker uses
  the internet, to download images and modules.
- Only the load balancer is reachable, and only from this computer.
- Reports contain no user name, computer name or folder path. They do contain your
  CPU count, memory size, operating system and Docker versions.
- Experiment files cannot name images, commands, folders or other targets.

See [SECURITY.md](SECURITY.md) for the security model and how to report a problem.

## Works with ArchLab

ArchLab is a separate tool that predicts the performance of the same architectures by
simulation. Both use the same experiment and result files, defined in
[contracts](contracts/SEMANTICS.md), so an experiment exported by ArchLab can be
measured here and the prediction compared with the measurement. Neither tool needs
the other.

## Known limitations

- Only the built-in reference application. No own applications, caches such as Redis,
  Kubernetes or remote hosts.
- The load balancer is often the first bottleneck because of its fixed quota. When
  it was saturated in our tests, three replicas did not give more throughput than
  one. See the [engineering summary](docs/engineering-summary.md).
- The load generator shares the computer with the services, and requests pass through
  Docker's port forwarding. Compare results from the same computer only.
- Results vary between runs. Use `repeat`.

## Build from source

With the Go version in [go.mod](go.mod):

```bat
go build -o infraforge.exe ./cmd/infraforge
```

`go run ./tools/package` builds the release archives. The same source gives
byte-identical files, see [docs/distribution.md](docs/distribution.md).
[CONTRIBUTING.md](CONTRIBUTING.md) explains tests and rules for changes, and
[docs/architecture.md](docs/architecture.md) how InfraForge works inside.

## License

[MIT](LICENSE). Licenses of the software it uses are in
[THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
