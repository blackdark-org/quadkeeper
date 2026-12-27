# Comparison with other tools

Checked on 2026-12-27 by reading code and documentation. We did not run these tools side by side, and they change quickly. Corrections are welcome.

## At a glance

| Tool | Input | Rootless | Rolls back when an update is unhealthy | Unit of rollback |
|---|---|---|---|---|
| **quadkeeper** (planned) | Quadlet and systemd files, optional templates | yes | yes | component |
| [Materia](https://github.com/stryan/materia) | Quadlet and systemd files, templates | yes | when a service fails or ends in the wrong state | source revision |
| [podcd](https://github.com/podcd/podcd) | Kubernetes Pod manifests | yes | only when the start fails | application |
| [FetchIt](https://github.com/containers/fetchit) | Quadlet, kube, raw, systemd, Ansible | yes | on apply errors, opt-in; does not check application health | Git target |
| [quadmatic](https://github.com/codyprime/quadmatic) | Quadlet files, templates | yes, managed by root | when a unit does not become active | whole run |
| [kuadrat](https://github.com/rifkyputra/kuadrat) | app repository with `kuadrat.json` | not checked | yes | app |
| [svcman](https://github.com/dintel/svcman) | subset of Quadlet | no | none found | – |
| [tendpup](https://github.com/mareastra/tendpup) | `.container` files | yes | no, out of scope | – |
| [syslet](https://github.com/xchangeee/syslet) | JSON or CUE specs | not checked | no, revert in Git | – |
| [quadit](https://github.com/ubiquitous-factory/quadit) | Quadlet files | yes | none found | – |
| [quad-ops](https://github.com/trly/quad-ops) | Docker Compose files | not checked | not checked | – |
| [doco-cd](https://github.com/kimdre/doco-cd) | Docker Compose, Swarm | not checked | not checked | – |
| [Flux](https://fluxcd.io/flux/) | Kubernetes, Helm | n/a | Helm releases, if configured | Helm release |

quad-ops is no longer maintained; its author recommends doco-cd.

## The closest ones

### Materia

The tool we used before, and the origin of our repository layout: components, Go templates, SOPS, plain files next to templates. It supports more sources than we plan to, such as OCI images, and several components can come from other repositories.

- **We borrow:** systemd control, SOPS, Git and locking code.
- **We do differently:** state and rollback per component instead of per source revision. See [ADR 0001](adr/0001-own-tool-instead-of-a-materia-fork.md).

### podcd

The most thorough recovery logic we found: state per application, limited retries with backoff, and a marker on disk that lets the next run undo a killed update. It also runs on Docker. If Kubernetes manifests suit you, look at it first.

- **We borrow:** the marker for killed updates, downloading images before stopping anything, and touching only files we own.
- **We do differently:** plain Quadlet files, timers and one-shot jobs as input. An update that starts and then turns unhealthy is rolled back; podcd [leaves it running and reports it](https://github.com/podcd/podcd/blob/main/docs/docs/reconciliation.md). We return to the last version that was confirmed healthy, which podcd [has as an open issue](https://github.com/podcd/podcd/issues/75). One failed update does not end the run for the others.

### quadmatic

Made for Fedora CoreOS. One root process manages many rootless users, including their accounts, networks and VLANs, and verifies commit signatures.

- **We borrow:** validating everything with Podman's Quadlet generator before changing the host.
- **We do differently:** a failure rolls back one component, not the whole run. We run without root and leave host setup to other tools.

### svcman

Mirrors Quadlet files from Git and saves its intentions before touching the host, so an interrupted run is completed later. Runs as root.

- **We borrow:** finding out which services to restart from the files they reference.
- **We do differently:** rootless support, health checks, rollback, templates and encrypted secrets.

### FetchIt

From the Podman organization, and the broadest in input formats. Rollback is off by default and [documented as best effort](https://github.com/containers/fetchit/blob/main/docs/lifecycle.rst).

- **We do differently:** health decides about a rollback, and it is on by default. We only handle Quadlet and systemd.

### Flux

The model for how this should feel: Git is the truth, drift is corrected, objects have clear conditions, and you can suspend them. It needs Kubernetes. If you already run a cluster, use Flux.

- **We borrow:** dependencies, `suspend` and `resume`, and state that is visible per object.

## Not a fit for this use case

- **kuadrat** builds your own app from a repository and deploys it with routing and TLS, with a health check and rollback. It is a small platform for your apps, not a way to manage a host full of existing images.
- **doco-cd** is mature and well documented, for Docker Compose and Swarm.
- **tendpup** is small on purpose and leaves out health checks and rollback.
- **syslet** generates Quadlet files from its own specs.
- **quadit** targets edge devices.
- **`podman auto-update`** pulls new images and can roll back a failed restart, but it does not manage files or read from Git.

## When not to use quadkeeper

- You run Kubernetes, or want to: use Flux or Argo CD.
- You use Docker Compose: use doco-cd.
- You want one server that controls many hosts: quadkeeper has none.
- You need something today: quadkeeper is not finished. Materia works now.
