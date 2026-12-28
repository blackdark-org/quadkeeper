<div align="center">

# quadkeeper

**GitOps for Podman Quadlet: updates your containers from Git and rolls back the ones that fail.**<br>
One binary per host, rootless or root. No Kubernetes, no central server.

[![CI](https://github.com/blackdark-org/quadkeeper/actions/workflows/ci.yml/badge.svg)](https://github.com/blackdark-org/quadkeeper/actions/workflows/ci.yml)
[![License](https://img.shields.io/github/license/blackdark-org/quadkeeper)](LICENSE)

[Design](docs/design.md) · [Comparison](docs/comparison.md)

</div>

> [!NOTE]
> quadkeeper is a prototype. It installs, checks and rolls back components from a local Git repository. Templates, secrets, remote repositories and notifications are missing. Do not use it for real services.

## Why

Podman Quadlet runs containers as systemd services, but getting changes from Git onto a host and recovering from a bad update is up to you.

- **Bad updates undo themselves**: a service that crashes or turns unhealthy goes back to the last version that worked.
- **One failure stays small**: other services on the host still get their updates.
- **Your files stay normal**: plain Quadlet files and systemd timers, with templates only where you want them.
- **You see what happened**: status per component, a history, Prometheus metrics and notifications through Apprise.

These are the goals. The [design](docs/design.md) describes how they are meant to work, and the [comparison](docs/comparison.md) shows what already exists.

## More

- [Contributing](CONTRIBUTING.md): dev setup and `mise run check`. Issues and PRs are welcome.

---

<p align="center">
<a href="https://github.com/blackdark-org/quadkeeper/issues/new">Report a bug</a> · License: <a href="LICENSE">GPL-3.0</a><br>
<sub>quadkeeper is not affiliated with Podman or Red Hat.</sub>
</p>
