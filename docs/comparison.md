# Comparison with other tools

Checked on 2026-12-29 by reading each project's newest code and documentation. We did not run these tools side by side, and they change quickly. Corrections are welcome.

## Why quadkeeper

The closest tools are [Materia](https://github.com/stryan/materia), [podcd](https://github.com/podcd/podcd) and [quadmatic](https://github.com/codyprime/quadmatic). All four take files from Git and can undo a bad update. quadkeeper differs in what happens next:

- **A container that turns unhealthy is rolled back.** quadkeeper [reads health from Podman](design.md#health). podcd [leaves an unhealthy update running and reports it](https://github.com/podcd/podcd/blob/main/docs/docs/reconciliation.md). Materia and quadmatic look at the state of the systemd unit, which reflects a healthcheck only if the unit waits for it (`Notify=healthy`). Materia then rolls back only if systemd gives up before Materia's own timeout does.
- **A late crash is caught.** Later runs [check the new version again](design.md#health) and roll it back if a service crashed or is unhealthy at that moment. By default, a version is confirmed after 10 minutes at the earliest. From then on, a failure is reported, not rolled back.
- **One failure stays in its component.** The other components still update, except those that [depend on one that is down](design.md#dependencies). Materia rolls back the whole repository and quadmatic the whole run. In podcd a newly failed update stops the pass before it reaches the remaining applications.
- **A bad commit is tried once.** quadkeeper [waits for a new version or `retry`](design.md#failure-policy). Materia and quadmatic apply the commit again on every later run. By default, podcd retries an update it rolled back five times, then every hour.
- **A rollback runs the image that was checked,** even if its tag has moved, because quadkeeper [pins images by digest](design.md#failure-policy). We found no pinning of container images in the other three.

quadkeeper is also new, and the other tools do things it does not: see [which one fits](#which-one-fits).

## The closest tools

| | quadkeeper | Materia | podcd | quadmatic |
|---|---|---|---|---|
| **Input** | Quadlet and systemd files, optional templates | Quadlet and systemd files, templates | Kubernetes Pod manifests | Quadlet files, templates |
| **Runs as** | root or rootless user | root or rootless (root is tested more) | rootless | root, for rootless users |
| **Rollback** | ✅ on by default | ⚠️ off by default | ✅ on by default | ✅ on by default |
| **Start fails** | ✅ rolled back | ⚠️ not if it outlasts the timeout | ✅ rolled back | ✅ rolled back |
| **Container unhealthy** | ✅ rolled back | ⚠️ needs `Notify=healthy`, depends on timeouts | ❌ reported, stays | ⚠️ needs `Notify=healthy` |
| **Crash shortly after** | ✅ rolled back | ❌ | ❌ | ❌ |
| **What goes back** | the component | all of the repository | the application | the whole run |
| **Bad commit** | tried once | applied again every run | 5 retries, then hourly (defaults) | applied again every run |
| **Container image pinned** | ✅ | none found | none found | none found |
| **Encrypted secrets** | SOPS | SOPS, age | env, file, Vault; no built-in SOPS or age | age |
| **Notifications** | Apprise | webhook | none found | none found |
| **Prometheus metrics** | file or HTTP | file | HTTP | HTTP |

✅ yes, ⚠️ with a condition, ❌ no. "None found" means that a search of the code and documentation showed nothing.

The rows assume that there is an earlier good version to go back to. quadkeeper rolls back only until the new version is confirmed. In Materia, rollback is [`rollback.kind = "service"`](https://github.com/stryan/materia/blob/master/docs/markdown/reference/materia-config.5.md), and the rows below "Rollback" assume it is set. Its timeout is 90 seconds by default for a container.

## Which one fits

| If you want | Look at |
|---|---|
| plain Quadlet files with health-based rollback per component | quadkeeper |
| sources other than one Git repository, such as OCI images or several repositories | Materia |
| Kubernetes manifests as input, or Docker as well as Podman | podcd |
| the tool to create the Linux users and VLANs too | quadmatic |
| Ansible or kube YAML next to Quadlet | FetchIt |

## Background

### Materia

The tool we used before, and the origin of our repository layout: components, Go templates, SOPS, plain files next to templates.

- **Better at:** OCI sources, components from other repositories, more ways to store secrets, and `.kube` and `.build` files.
- **We borrow:** systemd control, SOPS, Git and locking code.
- **Why we started our own:** [ADR 0001](adr/0001-own-tool-instead-of-a-materia-fork.md). To switch, see [Move from Materia](migrate-from-materia.md).

### podcd

The most thorough recovery logic we found: state per application, limited retries with backoff, and a marker on disk that lets the next run undo a killed update. If Kubernetes manifests suit you, look at it first.

- **Better at:** retrying a failure that passes by itself, running on Docker, and reading secrets from Vault.
- **We borrow:** the marker for killed updates, downloading images before stopping anything, and touching only files we own.
- **We do differently:** timers and one-shot jobs are input too. A rollback returns to the last version that was confirmed healthy, which podcd [has as an open issue](https://github.com/podcd/podcd/issues/75).

### quadmatic

Made for Fedora CoreOS. One root process manages many rootless users.

- **Better at:** host setup (accounts, networks, VLANs) and verifying commit signatures.
- **We borrow:** validating everything with Podman's Quadlet generator before changing the host.

### FetchIt

From the Podman organization, and the broadest in input formats: Quadlet, kube, raw, systemd and Ansible.

- **Rollback:** off by default, per Git target, and [documented as best effort](https://github.com/containers/fetchit/blob/main/docs/lifecycle.rst). It reacts to errors while applying and does not check application health. It is in no numbered release, only in the rolling `latest` pre-release.
- **We do differently:** health decides about a rollback, and it is on by default. We only handle Quadlet and systemd.

### Flux

The model for how this should feel: Git is the truth, drift is corrected, objects have clear conditions, and you can suspend them. It needs Kubernetes, and it can roll back failed Helm releases. If you already run a cluster, use Flux.

- **We borrow:** dependencies, `suspend` and `resume`, and state that is visible per object.

## Other tools

| Tool | Input | Rootless | Automatic rollback | In short |
|---|---|---|---|---|
| [svcman](https://github.com/dintel/svcman) | subset of Quadlet | ❌ | none found | syncs files and restarts units, finishes interrupted runs |
| [tendpup](https://github.com/mareastra/tendpup) | `.container` files | ✅ | ❌ out of scope | small on purpose, no health checks |
| [quadit](https://github.com/ubiquitous-factory/quadit) | Quadlet files | ✅ | none found | aimed at edge devices |
| [syslet](https://github.com/xchangeee/syslet) | JSON or CUE specs | no support found | ❌ apply the old specs again | generates the Quadlet files |
| [kuadrat](https://github.com/rifkyputra/kuadrat) | app repository with `kuadrat.json` | ❌ | ✅ per app, with health check | builds your app and routes it with TLS; alpha |
| [doco-cd](https://github.com/kimdre/doco-cd) | Docker Compose, Swarm | not documented | ⚠️ Swarm's own; none found for Compose | SOPS, notifications, metrics |
| [quad-ops](https://github.com/trly/quad-ops) | Docker Compose files | ✅ | ❌ manual command | no longer maintained; its author recommends doco-cd |

We borrow one idea from svcman: finding out which services to restart from the files they reference.

`podman auto-update` is not a GitOps tool: it pulls new images and can roll back a failed restart, but it does not manage files or read from Git.

## When not to use quadkeeper

- You run Kubernetes, or want to: use Flux or Argo CD.
- You use Docker Compose: use doco-cd.
- You want one server that controls many hosts: quadkeeper has none.
- You need `.kube`, `.build` or systemd template units: quadkeeper [does not handle them](design.md#scope).
- Your host has a Podman older than 5.4.
- You want something with many users behind it: quadkeeper is new.
<!-- gate test -->
