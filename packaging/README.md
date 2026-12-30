# InfraForge 1.0.0 - quick start

InfraForge starts a small web architecture (load balancer, 1-6 API replicas,
PostgreSQL) in Docker on your computer, measures it under load, removes it again
and writes a JSON report.

## What you need

- Docker with Linux containers and Docker Compose 2.24 or newer. On Windows,
  Docker Desktop includes both.
- About 1 GB of free disk space for Docker images.
- Internet access for the first run. It downloads the PostgreSQL and Go images and a
  few Go modules. Later runs work from Docker's cache.
- Free capacity in Docker: about 4 CPUs and 3.5 GB of memory. three-replicas needs
  about 6 CPUs and 4.5 GB.

You do not need Go, Git or the InfraForge source code.

| Platform | Status |
| --- | --- |
| Windows 11, Docker Desktop, amd64 | Primary tested platform |
| Linux, amd64 | Experimental. Tested only in containers |

## 1. Check the download

There is no installer. Extract the archive to any folder. To uninstall, delete it.

The executable is not signed, so Windows may show a warning about an unknown
publisher. Compare the archive's SHA-256 with the line in the published
`SHA256SUMS.txt`:

```bat
certutil -hashfile infraforge-1.0.0-windows-amd64.zip SHA256
```

If they differ, delete the file. Leave your antivirus and Windows protections on.

## 2. Run the first experiment (Windows CMD)

Start Docker Desktop and wait until it is running. Then, in the extracted folder:

```bat
infraforge.exe version
infraforge.exe doctor
infraforge.exe validate examples\smoke.json
infraforge.exe plan examples\smoke.json
infraforge.exe run examples\smoke.json
```

`doctor` must show only `[ok]`, `[info]` or `[warn]`. The first run can take a few
minutes. It worked if the last line is:

```text
Outcome: COMPLETED: success criteria met
```

On Linux, use `./infraforge` and forward slashes.

## 3. Look at the report

`run` prints the report's location, `runs\<run-id>\result.json`:

```bat
type runs\<run-id>\result.json
```

## 4. Confirm the cleanup

This list must be empty:

```bat
docker ps -a --filter "name=infraforge-"
```

Press Ctrl+C once to cancel a run, and wait until InfraForge has removed what it
created. If it could not (computer switched off, window closed, Docker stopped), run:

```bat
infraforge.exe cleanup runs\<run-id>
```

## 5. Repeat and compare

```bat
infraforge.exe repeat examples\smoke.json --count 3
infraforge.exe compare runs\<run-a>\result.json runs\<run-b>\result.json
```

## Examples

| File | What it does |
| --- | --- |
| `examples/smoke.json` | 4 users for 5 seconds: does everything work? |
| `examples/baseline.json` | 100 users for 60 seconds, one API replica |
| `examples/three-replicas.json` | The same load on three replicas |
| `examples/max-users.json` | 500 users, the most InfraForge accepts |

Copy one and change it to describe your own experiment. The format is defined by
`contracts/experiment.schema.json`; reports follow `contracts/result.schema.json`.

## How a run can end

| Last lines say | Exit code | Meaning |
| --- | --- | --- |
| `COMPLETED: success criteria met` | 0 | Valid measurement |
| `COMPLETED: success criteria NOT met` | 0 | Valid measurement; the architecture missed your targets |
| `FAILED EXECUTION: no metrics were reported` | 1 | Something broke; see `error:` and the run's `diagnostics` folder |
| `FAILED EXECUTION: cleanup failed` | 1 | Containers may remain; run `cleanup` |
| `CANCELLED` | 130 | You stopped it |
| only `error:` | 2 | The command or the experiment file is invalid |

## Good to know

- Everything runs on your computer. Only the load balancer is reachable, only
  from this computer, on a port Docker picks.
- Results compare local configurations. They do not predict production
  performance: the load generator shares the computer with the services.
- The load balancer is fixed at 250m CPU. At high request rates it can become the
  limit before the API does.
- Images named `infraforge/...:dev`, `golang` and `postgres` stay in Docker as a
  cache. You can delete them with `docker image rm`.
- `infraforge.exe help` lists all commands, `infraforge.exe help run` one of them.

License: LICENSE. Software it contains: THIRD-PARTY-NOTICES.txt. What changed:
RELEASE-NOTES.md. How it was built: BUILD-INFO.json.
