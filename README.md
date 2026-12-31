<div align="center">

# quadkeeper

**GitOps for Podman Quadlet: updates your containers from Git and rolls back the ones that fail.**<br>
One binary per host, rootless or root. No Kubernetes, no central server.

[![CI](https://github.com/blackdark-org/quadkeeper/actions/workflows/ci.yml/badge.svg)](https://github.com/blackdark-org/quadkeeper/actions/workflows/ci.yml)
[![License](https://img.shields.io/github/license/blackdark-org/quadkeeper)](LICENSE)

[Install](docs/install.md) · [Design](docs/design.md) · [Comparison](docs/comparison.md) · [Move from Materia](docs/migrate-from-materia.md)

</div>

> [!NOTE]
> quadkeeper is young. Its tests cover the failure cases on real systemd and Podman, but hardly any host uses it yet. The configuration can change before 1.0.

## Why

Podman Quadlet runs containers as systemd services, but getting changes from Git onto a host and recovering from a bad update is up to you.

- **Bad updates undo themselves**: a service that crashes or turns unhealthy before its update is confirmed goes back to the last version that worked.
- **One failure stays small**: other services on the host still get their updates.
- **Your files stay normal**: plain Quadlet files and systemd timers, with templates only where you want them.
- **You see what happened**: status per component, a history, notifications through Apprise, and Prometheus metrics with a Grafana dashboard and alert rules.

```console
$ quadkeeper status
Last run:         5 minutes ago
Last commit seen: 9be07d15

COMPONENT  STATE        RUNNING  REASON
backup     ready        2/3
paperless  rolled back  3/3      paperless.service became unhealthy
proxy      unconfirmed  1/1
```

## How it works

Each host fetches the repository, every 5 minutes or on a webhook. A directory in `components/` is updated and rolled back as one unit:

1. Its files are checked with Podman and systemd, and its images are downloaded. Until this works, the old version keeps running.
2. The new files are installed and only the services they affect are restarted.
3. A service has to become healthy. If it does not, the last good files, images and secrets come back.
4. A later run checks again. Only then the version counts as good.

It works with plain Quadlet files and systemd units. Go templates, values per host and user, [SOPS](https://github.com/getsops/sops) secrets, dependencies and a policy for components that must not be rolled back are there when you need them.

## Get started

[Install quadkeeper](docs/install.md), as root or as a rootless user. It takes one binary, a settings file and a systemd timer.

## More

- [Design](docs/design.md): every rule, setting and metric.
- [Comparison](docs/comparison.md) with other tools, and when not to use quadkeeper.
- [Contributing](CONTRIBUTING.md): dev setup and `mise run check`. Issues and PRs are welcome.

---

<p align="center">
<a href="https://github.com/blackdark-org/quadkeeper/issues/new">Report a bug</a> · License: <a href="LICENSE">GPL-3.0</a><br>
<sub>quadkeeper is not affiliated with Podman or Red Hat.</sub>
</p>
