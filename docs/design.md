# Design

Status: accepted 2026-12-28.

quadkeeper keeps the Podman services on a Linux host in line with a Git repository. It installs Quadlet files and systemd units, checks that updated services are healthy, and puts the last good version back when they are not. Terms are defined in [GLOSSARY.md](../GLOSSARY.md). How this differs from existing tools: [comparison.md](comparison.md).

## Scope

In scope: `.container`, `.pod`, `.network`, `.volume` and `.image` files, plain systemd units such as timers and one-shot services, and the config files they use. Rootless and root.

Out of scope:

- a central server or web interface; each host pulls from Git and works alone
- looking for new image versions; a tool like Renovate commits those
- a job scheduler; systemd timers do that
- host setup such as users, mounts, sysctls and firewall
- undoing changes to data
- `.build`, `.kube` and `.artifact` files, for now: a component that contains one is invalid. Images are built in CI. Reasons and other optional features: [#12](https://github.com/blackdark-org/quadkeeper/issues/12)
- systemd template units (`foo@.service`), for now: [#37](https://github.com/blackdark-org/quadkeeper/issues/37)

## Component states

A component is in exactly one state. The state is about the version from Git; the current health of each service is reported next to it.

| State | Meaning | Leaves the state when |
|---|---|---|
| Ready | Git's version runs and is confirmed | Git's version changes |
| Unconfirmed | Git's version passed its first check | a later run confirms or rejects it, or Git's version changes |
| Pending | Git's version is not installed yet: its files are invalid, a download failed, a dependency is down, or another component still owns one of its units | the cause is gone; tried on every run |
| Rolled back | Git's version failed, the last good version runs | Git's version changes, or someone runs `retry` |
| Held | Git's version failed and nothing was put back | Git's version changes, or someone runs `retry` |
| Suspended | Someone told the instance to leave it alone | someone runs `resume` |

A component's version is a hash of its rendered files and secret values, so a changed secret is a new version too. Settings in `component.toml` that only steer quadkeeper, such as `timeout`, are not part of it: they apply from the next run and do not retry a failed version. The hash is keyed with a random key that each instance creates for itself; a plain hash would let anyone who sees it test guesses for a weak secret. A commit that does not change a component's rendered files does not touch it.

The state is not stored. It follows from these saved facts, and the first matching row decides:

- **wanted**: the version Git describes now
- **installed**: the version quadkeeper last put on the host, and whether it passed its last check
- **last good**: the version a rollback returns to
- **failed**: the version that failed last, until `retry` or until another version is ready or unconfirmed

| Facts | State | The next run |
|---|---|---|
| suspended | Suspended | does nothing |
| wanted is the failed version, and the last good version, a different one, is installed and passed | Rolled back | does nothing |
| wanted is the failed version, anything else is installed | Held | does nothing |
| a run was interrupted while it changed the component | Pending | finishes the change |
| wanted is installed and passed, and is the last good version | Ready | does nothing |
| wanted is installed and passed, but is not the last good version | Unconfirmed | confirms or rejects it |
| anything else | Pending | installs the wanted version |

"Does nothing" is about updates; [manual changes](#manual-changes) are handled separately. Some results of these rules:

- Reverting a bad commit after a rollback makes the component ready without a restart, because the good version is already installed.
- Reverting it after a hold, or after a failed rollback, installs the good version again, because what is installed did not pass.
- An invalid commit on top of a held component makes it pending. When that commit is reverted, the component is held again, and the failed version is not tried a second time.
- `suspend` and `resume` do not make a failed version run again.

## A run

A timer, a webhook or a person starts a run. A lock keeps a second run of the same instance out.

1. Fetch the newest commit of the branch. If that fails, work with the last fetched one and report it.
2. Finish what an interrupted run left behind (see [Interruptions](#interruptions)).
3. Render all components for this host and user, then [validate](#validation) them. An invalid component becomes pending and keeps running as it is.
4. Remove the components that are gone from Git.
5. Confirm or reject every installed version that is not the last good one yet, also when Git already has a newer one.
6. For each pending component, in dependency order:
   1. Download its images. If that fails, the component is pending and keeps running as it is.
   2. Write down what is about to change, including the services to stop and restart.
   3. Stop units that are no longer part of it, install the files, reload systemd and restart the affected services.
   4. Check health. On failure, apply the failure policy.
7. Undo manual changes (see [Manual changes](#manual-changes)).
8. Write status and metrics, send notifications for state changes.

The state file is saved whenever a component is finished in one of these steps, so a later kill does not repeat work that is done.

Suspended components are left out of steps 2 and 4 to 7, and stay suspended when their files in Git are invalid. One failing component does not stop the others. That includes unexpected errors, such as a file that cannot be written: the component is left as it is, the run goes on with the others and ends with an error. Components are updated one after another, so a component that hits its health timeout delays those behind it.

### What restarts

A service restarts when its own unit or one of its secrets changes, or when a file from its component that it references changes. `restart_on` in `component.toml` covers references that cannot be detected.

Services are started without waiting for systemd (`--no-block`), and quadkeeper polls their state. A blocking start of a `Notify=healthy` container returns only after systemd's own timeout. The check begins once the unit has a new `InvocationID`; until then, systemd and Podman still describe the old container. `timeout` starts when the old processes are gone, so a broken version that stops slowly does not use up the time of the rollback. systemd kills them after the unit's `TimeoutStopSec`; quadkeeper gives up after 10 minutes. The wait ends early when a unit fails. Units are reset before a start, because systemd refuses the sixth start of a unit within 10 seconds, and a crash loop followed by a rollback gets there quickly.

systemd refuses to start a socket while its service runs. When a `.socket` file changes, quadkeeper therefore stops all sockets of the service and the service itself, and starts the sockets first. When only the service changes, the socket stays open and connections wait in it.

A service that is crashing, or that belongs to a version that failed, is stopped before systemd reloads. Otherwise systemd applies the `RestartSec` of the new files to the restart it was already waiting for. It can then start the new version just before quadkeeper does, and that restart would count as a crash of the new version.

What does not run is started, not restarted. `systemctl` hands over one unit after the other, and a restart of a network would interrupt the start that its container has just caused. A unit that has failed while systemd still has a job for it is not judged yet.

### Changed networks and volumes

Podman cannot change a network. It has to be deleted and created again, which stops every container on it, also those of other components. So a component with a changed `.network` file stays pending until one of these is true:

- someone ran `quadkeeper recreate <component>`, which counts for one update
- its `component.toml` sets `recreate_networks = true`
- the component has never worked, so there is nothing to protect

quadkeeper then stops what is on the network, deletes it, installs the new version, waits until the new network exists, and starts everything again that was running before, including services of suspended components. A rollback brings the old network back in the same way. When a container that quadkeeper did not install is on the network, the component stays pending.

A changed `.volume` file always stays pending while the volume exists, because deleting it deletes its data. Once someone has deleted the volume by hand, the next run creates the new one.

### Dependencies

A component waits only while a component it depends on is down, meaning one of its services is not running or is unhealthy. The dependency's state does not matter: one that was rolled back is running, so it does not block. If the dependent needed the new version, its own health check fails and it is rolled back as well.

`depends_on` also decides the order of all other steps, for example of starting services again. A dependency on a component that the user does not have, or a cycle, makes the components concerned pending. A component that uses a network or volume of another one should name it in `depends_on`: without that, it is held instead of pending when the network cannot be created.

### Validation

The rendered files of all components go to a private staging directory. Podman's Quadlet generator writes units from them, and `systemd-analyze verify` checks the plain units together with the generated ones. A component is invalid when one of its expected units is missing from the result or is rejected.

- The generator still writes the valid units when one file is broken, so one invalid component does not affect the others.
- It ignores plain units and gives no error for them, and prints no message when it writes to a directory. The message comes from a call with `--dryrun`.
- `systemd-analyze verify` rejects a unit whose program does not exist. On a host that is right, except for a script of the same component: it is only installed after the check. `validate` in CI reports it as a warning, because the program may exist only on the host.
- When a component is rejected, the others are checked against its installed version, because that is what stays on the host.
- Quadlet files can refer to other Quadlet files in the repository, and to `.network` and `.volume` files that something else installed in the same place: `/etc/containers/systemd` for root, `~/.config/containers/systemd` for a rootless user. quadkeeper never changes those. `validate` cannot know what is on the host and only gives a warning for them.
- systemd units belong at the top of the component. In a subdirectory they are config files, because some programs use the same file names. `validate` warns about them.
- A drop-in must belong to a unit of the same component. One that would apply to every container, such as `container.d/x.conf`, makes the component invalid.
- A Quadlet file whose `ServiceName`, `Alias` or `DefaultInstance` contains a `/` is invalid. The generator would create files outside its output directory. As a second barrier, it first runs with `--dryrun`, and nothing is written when a unit name in its output leads out of the directory.
- The generator is `/usr/libexec/podman/quadlet` or `/usr/lib/podman/quadlet`, depending on the distribution.

### Interruptions

Before a component changes, its new version is saved in full and the state file records the step that follows. After a kill or a crash, the next run repeats that step from the saved files, whether it was an update, a rollback or a removal, and then checks health as usual. Every step can be repeated without harm.

The state file is written to a temporary file, synced and renamed. If it cannot be read, the run stops with an error and changes nothing. Starting over with an empty state would lose every last good version.

## Health

| Service | Passes the first check when | Fails when |
|---|---|---|
| Has a healthcheck | its unit is active and Podman reports it healthy | Podman reports it unhealthy, its unit fails, or `timeout` passes |
| Has no healthcheck | its unit is active and stays up for `settle` | systemd restarts it, its unit fails, or `timeout` passes |
| Service of a socket | as above, or it stops without an error | as above |
| One-shot job | it is installed; the job is not run | |
| Network unit | it is active | its unit fails |
| Volume unit | it is active, or it stops without an error | its unit fails |
| Timer, path or socket | it is active | its unit fails |

A one-shot job is a plain service or a container with `Type=oneshot`, or any service that a timer or path of its component starts. So a backup container with a timer does not run when it is installed. A one-shot service with an `[Install]` section but no timer first runs at the next boot. Quadlet also generates one-shot units for networks and volumes; those are started like any other service.

The unit generated from an `.image` file is not treated as a service: quadkeeper never starts, restarts or checks it, and only reads the file for its image reference and download options. systemd still starts it when a volume needs it.

**Services of a socket.** A service that a `.socket` file of its component starts is on demand: it runs when someone connects and may stop again. quadkeeper starts it once after an update that affects it, also when it was not running, because otherwise nobody would know whether the new version works. So it has to be able to start without a waiting connection. After that, only a failure or bad health counts against it, not that it stopped. With an `[Install]` section it is meant to run all the time and is treated like any other service. A socket with `Accept=yes` needs a template unit, which is not supported.

`settle` is 5 seconds and `timeout` 5 minutes, unless the component sets them. A unit that waits for its next automatic restart is not active. Checking only the restart counter misses this case, because it still shows 0 while systemd waits out `RestartSec`.

Containers are found by the label `PODMAN_SYSTEMD_UNIT`, so a custom `ContainerName` does not matter. All of them are read with one Podman call. Every container of a pod is a service with its own check. `validate` warns about long-running services without a healthcheck.

**Confirmation.** A version becomes the last good one when a later run finds it healthy, without automatic restarts since the first check, and at least `confirm_after` (10 minutes by default) after it. Without this step, a service that crashes after 20 seconds would be saved as last good, and the next rollback would return to it. The minimum age matters when a webhook starts the next run two seconds later.

- A service that crashed, restarted by itself or became unhealthy since the first check rejects the version, and the failure policy applies. A service that someone stopped by hand looks the same to systemd and has the same effect.
- When a new commit arrives first, the usual rule applies: the version is confirmed if it is old enough and healthy, otherwise the last good version stays as it was. The new version is installed after that.
- When quadkeeper itself starts or restarts a service of an unconfirmed version, for example to undo a manual change or because an update of another component stopped it, the first check runs again and `confirm_after` starts over. If that check fails, the failure policy applies.
- After a reboot, the first check starts again with the full `timeout`, and so does `confirm_after`. Restarts during a boot, for example while a database is still starting, do not count.
- After confirmation, a failure is reported but no longer triggers a rollback, because the update is unlikely to be the cause.

A reboot is detected by a marker file with a random value in the instance's runtime directory, which is empty after every boot. Each installed version is saved with the value from its first check. A different value means that the check has to be repeated, however often a run is killed in between. The kernel's boot ID does not work here: in a container it stays the same after a restart.

**Health comes from Podman, not from systemd.** With `Notify=healthy`, systemd waits for the full start timeout even when Podman already reports the container as unhealthy. In a test with Podman 5.8.11 and systemd 259, Podman reported unhealthy within 5 seconds, while systemd waited for the 12-second timeout and then another 45 seconds for a process that ignored the stop signal. With a start timeout of 15 minutes, a bad update would stay down that long. quadkeeper reads the health status itself and stops waiting as soon as it is unhealthy.

## Failure policy

| Policy | Effect | For |
|---|---|---|
| `rollback` (default) | the last good files and images run again | most components |
| `hold` | everything stays as it is, and it is reported | components whose data may already be migrated |

- A failed version is not retried by itself, because every try means downtime. Failed downloads change nothing and are retried on every run.
- A component without a last good version is held, whatever its policy.
- A rollback passes the same first check as an update. If it fails, the component is held.
- The last good version is a full copy of the rendered files and secret values. A rollback needs neither Git nor the SOPS key.

**Images.** A tag such as `latest` can point to another image later. When quadkeeper installs a version, it adds a Quadlet drop-in to each container that names the image by digest, unless the unit does so already. This also covers containers that get their image from an `.image` file. The drop-ins belong to the installed version and to the saved last good one. So a rollback, a restart or a reboot always runs the image that was checked.

The digest is looked up only when the image reference in Git is new. If the installed or the last good version of the component already uses the same reference, its digest is kept, so editing an env file never brings a new image. This also means that a moved tag alone does not update anything; the commit that changes the tag or digest does.

The pin is on the container and not on the `.image` file, because an image unit asks the registry on every start, even for a digest that is already on the host. In a test with an unreachable registry, only the container with its own pin started.

quadkeeper downloads missing images itself before an update or a rollback, with the options from the `.image` file such as `AuthFile`. 

`podman image prune --all` deletes every image that no container uses. Between an update and its confirmation, and while a component is held, that includes the last good image. For that time quadkeeper creates a container from it that is never started; Podman then keeps the image. These containers are named `quadkeeper-keep-…` and are deleted when they are not needed any more. `podman system prune` and `podman container prune` still delete them, and a rollback after that needs the registry.

## Repository layout

The config format has no stability promise before 1.0.

```text
hosts.toml                  # which host and user gets which components
values/
  shared.toml
  server1.toml              # one host
  server1.apps.toml         # one user on that host
secrets/                    # SOPS files, named like the files in values/
  shared.yaml
components/paperless/
  component.toml            # optional
  db.container
  paperless.container.gotmpl
  paperless.env.gotmpl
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
recreate_networks = true           # default: ask, see "Changed networks and volumes"

[health]
settle = "5s"
timeout = "10m"
confirm_after = "10m"

[restart_on]                       # unit = files that restart it
"paperless.container" = ["extra.conf"]

[podman_secrets]                   # Podman secret = key in secrets/
paperless-db = "paperless.db_password"
```

Services are found from the files; they need no listing. File names of units must be unique per host and user, and so must the names of Podman secrets.

- Files ending in `.gotmpl` are Go templates. A missing value is an error. All other files are installed unchanged. `component.toml` cannot be a template.
- Templates read `.values`, `.secrets`, `.host` and `.user`. Besides the functions built into Go there are `join "," .values.list` and `json .values.table`. The file for the user overrides the file for the host, which overrides the shared one. Tables are merged key by key, everything else is replaced.
- Small per-host changes can use Quadlet drop-ins (`foo.container.d/*.conf`) in place of template conditions.
- The host is found under its host name, or under the name given with `--host`. A host or user that `hosts.toml` does not have is an error, so a typo cannot remove anything.
- A mistake that concerns one component, such as a missing value or a component that does not exist, makes only that one pending.
- `validate` checks all hosts without touching one, so it can run in CI. It needs Podman and systemd on the machine, but no SOPS key: the names of the secrets are readable without it.

## Secrets

Secrets are SOPS files in the repository, decrypted in memory. SOPS finds its key the usual way, for example through `SOPS_AGE_KEY_FILE`. They reach a service as a Podman secret or a rendered env file. Values never appear in plans, logs, errors or notifications.

Unit files cannot use secrets; `.secrets` is empty there, so a template that tries fails. systemd shows the content of units to every user on the host.

quadkeeper creates, replaces and deletes only its own Podman secrets, by the same rules as for [files](#removal). It recognises them by a label with the name of the component. Another label holds a keyed hash of the value, so a secret that someone changed or deleted is noticed and restored without reading it. Replacing a secret does not affect a running container; it sees the new value after its restart.

Installed files, saved versions and the staging directory can contain secret values. The `quadkeeper` and component directories are readable only by the instance's user (0700). Files and subdirectories inside keep the mode from Git, because a container that runs as another user must still be able to read a mounted config file. Files left in the staging directory are deleted at the start of the next run.

## Instances

One instance per user, root included. All instances of a host read the same repository and take only the components listed for their user. They share no state and cannot order work between each other. State records the user, so a root instance that manages several users stays possible. See [ADR 0003](adr/0003-one-instance-per-user.md).

### Paths

| | Root | Rootless |
|---|---|---|
| Quadlet and config files | `/etc/containers/systemd/quadkeeper/<component>/` | `~/.config/containers/systemd/quadkeeper/<component>/` |
| Plain systemd units | `/etc/systemd/system/` | `~/.config/systemd/user/` |
| Instance settings | `/etc/quadkeeper/config.toml` | `~/.config/quadkeeper/config.toml` |
| State, saved versions, Git clone | `/var/lib/quadkeeper/` | `~/.local/state/quadkeeper/` |
| Lock, staging, reboot marker | `/run/quadkeeper/` | `$XDG_RUNTIME_DIR/quadkeeper/` |

Quadlet files can refer to config files of their component with a relative path such as `./app.conf`; plain systemd units need the absolute path. Rootless instances need lingering turned on for the user.

### Settings of an instance

```toml
repository = "ssh://git@git.example.org/me/services.git"   # or https://
branch = "main"
host = "server1"                                           # default: the host name

[git]
ssh_key_file = "/etc/quadkeeper/id_ed25519"                # for SSH
known_hosts_file = "/etc/quadkeeper/known_hosts"           # default: that of the user
username = "me"                                            # for HTTPS
password_file = "/etc/quadkeeper/git-token"

[sops]
age_key_file = "/etc/quadkeeper/age.key"

[notifications]
url = "http://apprise.example.org:8000/notify/home"        # or url_file, if the address is secret
tag = "ops"                                                # optional
only_problems = false                                      # true leaves out updates that work

[metrics]
file = "/var/lib/node_exporter/quadkeeper.prom"            # written after every run

[serve]                                                    # only for the permanent mode
listen = "127.0.0.1:9853"
interval = "5m"
webhook_secret_file = "/etc/quadkeeper/webhook-secret"     # without it there are no webhooks
```

Credentials are only read from files. An address that contains a password is refused, and so is an `https://` address with a user name or a query, which can be a token: errors quote the address.

The local clone holds only the newest commit of the branch. It is replaced by a new one when it is damaged, when the address changes, and after 50 fetches, because each of them adds a file. The old clone stays until the new one is complete.

### Commands

`run`, `status`, `history [<component>]`, `validate`, `version`, `retry <component>`, `recreate <component>`, `suspend <component>`, `resume <component>` and `serve`. `run --repo <path>` uses a local repository without a settings file.

- `run` and `status` exit with an error when a component is pending, rolled back or held, when a service does not work, or when the last run had an error.
- `run` waits for another run of the instance to end.
- `retry`, `recreate`, `suspend` and `resume` wait for the lock and change only the saved facts. The next run acts on them.
- `retry` clears the failed version. It is an error for a component that is not rolled back or held.

`serve` is the permanent mode. It uses the same code for a run as the timer mode and reads its settings once, at the start. A run starts at once, then at a fixed interval, and when `POST /webhook` receives a valid signature (HMAC-SHA256 in `X-Hub-Signature-256`, as sent by GitHub and Forgejo). Webhooks that arrive during a run lead to one more run. It also answers `/metrics` and `/healthz`, and listens on localhost unless configured otherwise. It has no TLS, so put a reverse proxy in front of it when webhooks come from another network.

## Removal and manual changes

### Removal

- A component that disappears from Git is stopped, then its installed files are deleted and systemd is reloaded. Podman volumes and networks and all other data stay. When the component comes back, Podman uses them as they are, even if their files have changed in the meantime. The same applies to a single unit that disappears from a component.
- quadkeeper follows no link that leads out of the directory of a component, because a container could have put it there. A component whose files are behind such a link fails with an error until the link is gone. To keep data on another disk, mount it there or name its path in the unit.
- quadkeeper only touches files it installed. When a file it wants to install already exists and is not its own, the component is pending and the file stays unchanged.
- The exception is names that start with `.quadkeeper-`. They are reserved for files that are still being written, and a component that contains one is pending. Before writing, quadkeeper deletes whatever has the temporary name of that file, no matter who made it. Otherwise a container could block the updates of its component with a directory of that name.
- When Git has no components for this instance but some are installed, the run is refused, unless it is started with `--allow-empty`.
- A suspended component that disappears from Git stays until `resume`.
- A unit belongs to one component. When it moves to another one, the new component is pending until neither the installed nor the last good version of the old component contains the unit. The service is down in between, for at least `confirm_after`.
- A renamed component is removed and installed again, without a last good version.

### Manual changes

Edited or deleted files are restored, and services that are not running are started once per run. The reference is always the installed version, so a rolled back component returns to its last good files and not to the failed ones. A restored file restarts the services that use it.

- Suspended components are left alone, and so are components whose installed version did not pass its check. That covers every held component.
- A service of an unconfirmed version that was stopped by hand before the run has already led to a rejection in step 5. One that stopped during the run, because an update of another component took it down, is started and checked again.
- One-shot jobs are never started. Only their timers are. The same goes for services of a socket.
- The files are compared with the saved copy on every run. A run that is killed after restoring a file still restarts the services that use it in the next run.
- For a confirmed version, starting a stopped service does not change the state of its component. `status` shows whether it runs.
- Plain units with an `[Install]` section are enabled without being started by that, and enabled again when someone disabled them. They are disabled when they are removed.
- `suspend <component>` stops all changes to a component until `resume`. `status` keeps showing it.

## Observability

- `status` shows when the last run ended and the last commit that a run read, even if that run failed. For each component it shows the state, the last error and which services do not work. `--json` prints the same as JSON.
- Only the JSON output has the commit that each component was installed from. A component keeps that commit until its version changes, so next to the last commit it would look like a missed update.
- `history` shows the last 20 results per component with their commits: installed, confirmed, failed, rolled back, rollback failed. The last one has the commit that is installed now.
- The log is JSON when it goes to the journal, otherwise text. Every state change is one entry with the message `state changed`.

**State changes.** At the end of a run, the state, the version and the failing services of each component are compared with what the last run reported. A difference is logged and sent as a notification, once. So a service that fails long after its confirmation is reported as well. Runs that end with an error are reported when that begins and when it is over; a repository that cannot be fetched counts after an hour.

**Notifications** go to an [Apprise API](https://github.com/caronc/apprise-api) server, one message per run. It is Markdown; services that cannot show it print the marks as they are. The worst change comes first. Commits link to GitHub, GitLab or Codeberg when the repository is there. Changes wait in the state file until Apprise accepts them. Of each component only the latest state is kept, with the last trouble before it, so that a recovery is still visible as one. When Apprise reaches only some of its services, the message is sent three times at most, because each attempt repeats it for the others. For Discord, add `format=markdown&overflow=split` to its address in Apprise: the first shows the message as a card in the colour of its severity, the second splits messages over 2000 characters, which Discord refuses. Run Apprise on another machine than the one it reports about.

**Metrics** for Prometheus are written to a file after every run, for the textfile collector of the node exporter, or served by `serve`. They all have the label `user`, so the files of several instances on a host do not collide.

| Metric | Meaning |
|---|---|
| `quadkeeper_component_state{component,state}` | 1 for the current state |
| `quadkeeper_service_up{component,service}` | whether a service works |
| `quadkeeper_updates_total`, `quadkeeper_update_failures_total`, `quadkeeper_rollbacks_total` | per component |
| `quadkeeper_last_run_timestamp_seconds`, `quadkeeper_last_run_duration_seconds`, `quadkeeper_last_run_success` | the last run; a rolled back component does not make it unsuccessful |
| `quadkeeper_fetch_success`, `quadkeeper_notifications_pending`, `quadkeeper_build_info{version}` | |

`packaging/monitoring` has a Grafana dashboard and alert rules for them. One rule fires on an old `last_run_timestamp_seconds`, because a quadkeeper that no longer runs cannot report that itself.

## Failure cases

These cases work, rootless and as root:

1. The image cannot be downloaded: the old version keeps running.
2. The new version crashes immediately: rolled back in the same run. Also with `Restart=always` and a restart delay longer or much shorter than `settle`.
3. The new version crashes after 20 seconds: rolled back in the next run.
4. The healthcheck fails: rolled back, or held if the component says so. Also with `Notify=healthy`, without waiting for systemd's timeout.
5. One component fails or is invalid: the others still update.
6. quadkeeper is killed at any step of an update, a rollback or a removal: the next run recovers.
7. The host reboots before confirmation: a good version is not rolled back. A restart of the test container stands in for the reboot.
8. The rollback fails: the component is held and reported.
9. Every component disappears from Git: refused.
10. Nothing changed: no restarts.
11. A bad commit is reverted: after a rollback the component is ready again without a restart; after a hold or a failed rollback the good version is installed. An invalid commit in between does not bring the failed version back.
12. Files are edited and services stopped by hand, in each state: files return to the installed version and stopped services run again; held and suspended components are left alone. An unconfirmed version with a stopped service is rolled back.
13. The tag of the last good image points to another image: a rollback and a restart both run the old one.

They run as unit tests against a simulated host. The end-to-end tests in a container with systemd and Podman check that both behave like the simulation.

A case that needs a seventh state or a special exception is a reason to stop and reconsider the design.

A separate benchmark checks 50 services without changes in under 2 seconds on a developer machine. It is not a CI test, because shared CI machines vary too much.
