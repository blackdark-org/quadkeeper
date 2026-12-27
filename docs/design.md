# Design

Status: accepted 2026-12-28. No code yet; the prototype comes first and can still change this.

quadkeeper keeps the Podman services on a Linux host in line with a Git repository. It installs Quadlet files and systemd units, checks that updated services are healthy, and puts the last good version back when they are not. Terms are defined in [GLOSSARY.md](../GLOSSARY.md). How this differs from existing tools: [comparison.md](comparison.md).

## Scope

In scope: `.container`, `.pod`, `.network`, `.volume`, `.image`, `.build` and `.kube` files, plain systemd units such as timers and one-shot services, and the config files they use. Rootless and root.

Out of scope:

- a central server or web interface; each host pulls from Git and works alone
- looking for new image versions; a tool like Renovate commits those
- a job scheduler; systemd timers do that
- host setup such as users, mounts, sysctls and firewall
- undoing changes to data

## Component states

A component is in exactly one state. The state is about the version from Git; the current health of each service is reported next to it.

| State | Meaning | Leaves the state when |
|---|---|---|
| Ready | Git's version runs and is confirmed | Git's version changes |
| Unconfirmed | Git's version passed its first check | the next run confirms or rejects it |
| Pending | Git's version is not installed yet: a download failed or a dependency is down | the cause is gone; tried on every run |
| Rolled back | Git's version failed, the last good version runs | Git's version changes, or someone runs `retry` |
| Held | Git's version failed and nothing was put back | Git's version changes, or someone runs `retry` |
| Suspended | Someone told the instance to leave it alone | someone runs `resume` |

A component's version is the hash of its rendered files, so a changed secret or value is a new version too. A commit that does not change a component's rendered files does not touch it.

## A run

A timer or a webhook starts a run. Only one run per instance is active at a time.

1. Fetch the repository. If that fails, work with the last fetched commit.
2. Render all components for this host and user, then validate them all with Podman's Quadlet generator. An invalid component changes nothing and is reported. A commit that would remove every component is refused.
3. Confirm or reject the unconfirmed components from the last run.
4. For each changed component, in dependency order:
   1. Download its images. If that fails, the component is pending and keeps running as it is.
   2. Write down what is about to change, so a killed run can be completed or undone.
   3. Install the files and restart the affected services.
   4. Check health. On failure, apply the failure policy.
5. Undo manual changes to installed files and start services that were stopped by hand.
6. Save state, write status and metrics, send notifications for state changes.

One failing component does not stop the others.

### What restarts

A service restarts when its own unit changes, or when a file from its component that it references changes. `component.toml` covers references that cannot be detected.

### Dependencies

A component waits only while a component it depends on is down. A dependency that was rolled back is running, so it does not block. If the dependent needed the new version, its own health check fails and it is rolled back as well.

## Health

| Service | Passes the first check when |
|---|---|
| Has a healthcheck | Podman reports it healthy |
| Has no healthcheck | it stays up for 5 seconds without a restart (configurable) |
| One-shot job or timer | it is installed; the job is not run |

`validate` warns about long-running services without a healthcheck.

**Confirmation.** A version becomes the last good one only when the next run finds it healthy and without restarts in between. Without this step, a service that crashes after 20 seconds would be saved as last good, and the next rollback would return to it. A service that is still starting stays unconfirmed. After that, a failure is reported but no longer triggers a rollback, because the update is unlikely to be the cause.

**Health comes from Podman, not from systemd.** With `Notify=healthy`, systemd waits for the full start timeout even when Podman already reports the container as unhealthy. In a test with Podman 5.8.11 and systemd 259, Podman reported unhealthy within 5 seconds, while systemd waited for the 12-second timeout and then another 45 seconds for a process that ignored the stop signal. With a start timeout of 15 minutes, a bad update would stay down that long. quadkeeper reads the health status itself and stops waiting as soon as it is unhealthy.

## Failure policy

| Policy | Effect | For |
|---|---|---|
| `rollback` (default) | the last good files and images run again | most components |
| `hold` | everything stays as it is, and it is reported | components whose data may already be migrated |

- A failed version is not retried by itself, because every try means downtime. Failed downloads change nothing and are retried on every run.
- A component without a last good version is held, whatever its policy.
- A component is also held when the rollback itself fails.
- Rolling back needs the old image. The last good image IDs are recorded, and the images must survive an image cleanup on the host.

## Repository layout

The config format has no stability promise before 1.0.

```text
hosts.toml                  # which host and user gets which components
values/                     # shared and per-host values
secrets/                    # SOPS files
components/paperless/
  component.toml            # optional
  db.container
  paperless.container.gotmpl
```

```toml
# hosts.toml
[hosts.server1.users.apps]
components = ["proxy", "paperless"]

[hosts.server1.users.root]
components = ["backup"]
```

```toml
# components/paperless/component.toml
depends_on = ["proxy"]
on_failure = "hold"

[health]
settle = "5s"
timeout = "10m"
```

Services are found from the files; they need no listing. File names of units must be unique per host and user.

- Files ending in `.gotmpl` are Go templates. A missing value is an error. All other files are installed unchanged.
- Small per-host changes can use Quadlet drop-ins (`foo.container.d/*.conf`) in place of template conditions.
- `validate` checks everything without touching a host, so it can run in CI.

## Secrets

Secrets are SOPS files in the repository, decrypted in memory. They reach a service as a Podman secret or a rendered env file. Values never appear in plans, logs, errors or notifications. The saved last good version contains rendered secrets and is readable only by the instance's user.

## Instances

One instance per user, root included. All instances of a host read the same repository and take only the components listed for their user. They share no state and cannot order work between each other. State records the user, so a root instance that manages several users stays possible. See [ADR 0003](adr/0003-one-instance-per-user.md).

## Removal and manual changes

- A component that disappears from Git is stopped and its installed files are removed. Volumes and data are never deleted.
- quadkeeper only touches files it installed.
- `suspend <component>` stops all changes to a component until `resume`. `status` keeps showing it.

## Observability

- `status` shows state, version, last error and time per component, as text or JSON.
- A history of recent updates and rollbacks.
- Every state change is written to the journal as JSON.
- Notifications go to an [Apprise API](https://github.com/caronc/apprise-api) server, only on state changes. A failed delivery is tried again on the next run. Apprise should run on another machine than the one it reports about.
- Prometheus metrics as a file when started by a timer, over HTTP when running permanently.

## Prototype

The prototype decides whether the project goes ahead. It contains the recovery logic only: a local Git repository, plain files, health checks, rollback, saved state and `status`. Templates, SOPS, Apprise and metrics come after it.

It must pass these cases rootless and as root, in a systemd container with Podman:

1. The image cannot be downloaded: the old version keeps running.
2. The new version crashes immediately: rolled back in the same run.
3. The new version crashes after 20 seconds: rolled back in the next run.
4. The healthcheck fails: rolled back, or held if the component says so.
5. One component fails: the others still update.
6. quadkeeper is killed at any step: the next run recovers.
7. The host reboots before confirmation: a good version is not rolled back.
8. The rollback fails: the component is held and reported.
9. Every component disappears from Git: refused.
10. Nothing changed: no restarts, and 50 services are checked in under 2 seconds.

Stop and reconsider when a case needs a seventh state or a special exception.

The container does not cover everything. Before the first real use, the same cases run once on a machine with the target operating system.

## Open questions

- **Changed networks.** Podman must recreate a network to change it, which stops every container on it, across components. Until decided, a changed network is reported and not applied.
- **Image cleanup.** How to protect last good images from `podman image prune --all`.
