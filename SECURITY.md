# Security

## Reporting a vulnerability

Please do not describe a vulnerability in a public issue. Use the repository's
**Security** tab and choose **Report a vulnerability**, which is visible only to the
maintainer. If that button is missing, open an issue that only asks for a private
contact, without details.

Include the InfraForge version (`infraforge version`), your operating system and
Docker version, and the steps to reproduce the problem. This is a small project
without a guaranteed response time.

Only the latest release receives fixes.

## Security model

InfraForge is a local developer tool. It assumes that you trust your own computer
and that experiment files may come from someone else.

| Boundary | What InfraForge does |
| --- | --- |
| Experiment files | Strict validation. They cannot name images, commands, mounts, paths or network targets |
| Network | Only the load balancer is reachable, on `127.0.0.1` with a port Docker picks. The database network has no outside access |
| Load | Sent only to the run's own load balancer. External targets are not possible |
| Docker engine | Only a local engine is accepted |
| Containers | No privileged mode, host folders or Docker socket. The two InfraForge services run without root |
| Database | New random passwords for each run. The API can only read one table |
| Cleanup | Removes only resources with the run's exact project label |
| Docker command line | Called with argument lists, never through a shell |

## Known limits

- Whoever can control Docker controls the computer. InfraForge needs that access,
  and other Docker users on the same computer can read a running container's
  settings, including its temporary passwords.
- While a run is active, any program on the computer can call the load balancer.
- Base images and Go modules come from Docker Hub and the Go module proxy. Base
  images are pinned by digest and modules by `go.sum`.
- Executables are not signed. Compare the SHA-256 checksum with the release page.
