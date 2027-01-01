# Install quadkeeper

You need:

- Linux on amd64 or arm64 with systemd and Podman 5.4 or newer. The end-to-end tests run with 5.4 and 6.2.
- a Git repository with your services, reachable from the host. The [design](design.md#repository-layout) describes its layout.

quadkeeper runs once per user. Root and each rootless user have their own installation, settings and components, and can share one repository.

## 1. Install the program

```bash
version=0.4.1 # x-release-please-version
arch=amd64    # or arm64
name="quadkeeper_${version}_linux_$arch"
curl -fLO "https://github.com/blackdark-org/quadkeeper/releases/download/v$version/$name.tar.gz"
gh attestation verify "$name.tar.gz" --repo blackdark-org/quadkeeper
tar -xzf "$name.tar.gz"
sudo install -m 0755 "$name/quadkeeper" /usr/local/bin/quadkeeper
```

`gh attestation verify` proves that the archive was built by this repository. Without the GitHub CLI, compare the archive with `checksums.txt` from the same release.

## 2. Describe the host in the repository

`hosts.toml` names the components of each user. This is enough for a first try:

```text
hosts.toml
components/hello/hello.container
```

```toml
# hosts.toml
[hosts.server1.users.apps]
components = ["hello"]
```

```ini
# components/hello/hello.container
[Container]
Image=docker.io/library/caddy:2
PublishPort=8080:80
HealthCmd=wget -q --spider http://127.0.0.1/
HealthInterval=10s

[Service]
Restart=always

[Install]
WantedBy=default.target
```

`server1` is the output of `hostname`, unless the settings say otherwise. A service without a healthcheck only has to stay up to count as working, so add healthchecks where you can.

Check the repository before you push it. This works on any machine with Podman and systemd, and does not change it:

```bash
quadkeeper validate --repo .
```

## 3. Configure the user

For a rootless user, all commands run as that user. First let its services run without a login:

```bash
sudo loginctl enable-linger apps
```

The settings are in `~/.config/quadkeeper/config.toml`, for root in `/etc/quadkeeper/config.toml`:

```toml
repository = "ssh://git@git.example.org/me/services.git"
host = "server1"

[git]
ssh_key_file = "/home/apps/.config/quadkeeper/id_ed25519"

[sops] # only if the repository contains secrets
age_key_file = "/home/apps/.config/quadkeeper/age.key"
```

The SSH key needs read access only. The server has to be in the user's `~/.ssh/known_hosts`. For HTTPS, set `username` and `password_file` instead of `ssh_key_file`. The [design](design.md#settings-of-an-instance) lists every setting, including notifications, metrics and webhooks.

Then run it once by hand:

```bash
quadkeeper run
quadkeeper status
```

`hello` is `unconfirmed` now. A run that is at least 10 minutes later makes it `ready`.

If the first start of a rootless service takes more than a minute, look at `systemctl is-active network-online.target`. Podman waits for this target before it starts rootless containers, and on some hosts nothing activates it. `sudo systemctl add-wants multi-user.target network-online.target` does.

## 4. Run it regularly

With a timer, every 5 minutes. The unit files are in the archive from step 1. In another shell, such as the rootless user's, first run step 1 up to `tar` again in a directory of that user. That sets `$name` and unpacks the files.

As a rootless user. If you switched to that user with `sudo` or `su`, first run `export XDG_RUNTIME_DIR=/run/user/$(id -u)`. Without it, `systemctl --user` cannot connect.

```bash
mkdir -p ~/.config/systemd/user
cp "$name"/systemd/user/quadkeeper.{service,timer} ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now quadkeeper.timer
```

As root:

```bash
cp "$name"/systemd/system/quadkeeper.{service,timer} /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now quadkeeper.timer
```

`quadkeeper.service` fails while a component needs attention, so tools that watch for failed units notice it too.

If you want webhooks or metrics over HTTP, use `quadkeeper-serve.service` instead of the service and the timer. It runs all the time.

## Monitoring

Let the node exporter collect the metrics, by writing them to the directory of its [textfile collector](https://github.com/prometheus/node_exporter#textfile-collector):

```toml
[metrics]
file = "/var/lib/node_exporter/quadkeeper.prom"
```

The user of the instance must be able to write to that directory. If there are several instances on a host, give each its own file.

The archive contains two files in `monitoring/` that work with these metrics:

- `alerts.yml`: alert rules for Prometheus or vmalert. If the timer pauses for more than an hour, for example at night, raise the limit in `QuadkeeperNotRunning`.
- `grafana-dashboard.json`: the state of all components now and over time, broken services, and the runs. Import it in Grafana or put it in a directory that Grafana provisions dashboards from.

## Everyday commands

| Command | Use |
|---|---|
| `quadkeeper status` | what runs, and what is wrong |
| `quadkeeper history paperless` | recent updates and rollbacks, with their commits |
| `quadkeeper retry paperless` | try a failed version again, for example after fixing something outside Git |
| `quadkeeper suspend paperless` | leave it alone while you work on it; `resume` ends that |
| `journalctl --user -u quadkeeper.service` | what a run did; without `--user` for root |

After a rollback, the usual way forward is a new commit. The failed version is not tried again.

## Update or remove quadkeeper

To update, replace the program. A running `quadkeeper-serve.service` needs a restart. Your services keep running in both cases.

To remove it but keep your services, disable the timer or `quadkeeper-serve.service` and delete the program. The installed files stay where they are and systemd keeps starting them. Containers named `quadkeeper-keep-…` can be deleted.
