# Contributing

Bug reports, corrections and small improvements are welcome. Please open an issue
before a larger change, so its scope can be agreed first.

## Set up

You need the Go version in `go.mod`. Docker is only needed for real runs.

```bat
go build -o infraforge.exe ./cmd/infraforge
go vet ./...
go test ./...
```

The race detector also needs a C compiler, for example MinGW `gcc` on Windows:

```bat
set CGO_ENABLED=1
go test -race ./...
```

Real Docker tests start and remove their own containers. They take a few minutes:

```bat
set INFRAFORGE_DOCKER_TESTS=1
go test -count=1 -v ./test/smoke
set INFRAFORGE_DOCKER_TESTS=
```

Set `INFRAFORGE_TEST_EXE` to an absolute path to test an existing executable.

## Rules for changes

- Run `gofmt`, `go vet` and the tests. Add a test for a behavior change.
- **Shared contract.** Do not edit the schemas, `SEMANTICS.md` or the fixtures in
  `contracts/`. Other tools use the same files byte for byte, and a test checks
  their hashes. Propose a contract change in an issue first.
- **Measured services.** A change to `cmd/catalog-api`, `cmd/load-balancer` or the
  packages they use changes what is measured. New results are then not comparable
  with old ones. Say so in the pull request.
- **Safety limits** (users, CPU, memory, requests) and the balancer's CPU quota are
  part of the product, not defaults to tune.
- **Cleanup** may only remove resources with the run's exact project label. Never
  add a prune command.
- **Numbers** in documentation must come from real runs. State the workload and the
  environment.
- A new source file must be added to `packaging/public-source.txt`. After changing
  a dependency, run `go run ./tools/package -notices`.
- Do not include `runs` folders, credentials or absolute local paths.

Architecture and design decisions are explained in
[docs/architecture.md](docs/architecture.md).

By contributing, you agree that your contribution is licensed under the
[MIT License](LICENSE).
