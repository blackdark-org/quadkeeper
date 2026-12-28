# Move from Materia

Based on the documentation of Materia 0.8.3. Both tools can run on the same host while you move one component after another, because quadkeeper leaves files and units alone that it did not install. A component that still belongs to Materia is `pending` with the reason, and keeps running.

Start with something unimportant and leave the rest for later days.

## Prepare the repository

Use a new repository or branch, so that Materia keeps its own.

| Materia | quadkeeper |
|---|---|
| `MANIFEST.toml`, `[Hosts.server1]` | `hosts.toml`, `[hosts.server1.users.root]`; the user is part of it |
| Roles | none, list the components per user |
| `components/x/MANIFEST.toml` | `components/x/component.toml`, only if you need it |
| `[[Services]]` | not needed, services are found from the files |
| `RestartedBy` | found for files the unit mentions; `[restart_on]` for the others |
| `ReloadedBy` | a restart |
| `Defaults` and attributes | `values/*.toml`, for everyone, a host or a user |
| Encrypted attributes | SOPS files in `secrets/*.yaml` |
| `Secrets = ["db_password"]` | `[podman_secrets]` with the full name of the Podman secret |
| `{{ .containerTag }}` | `{{ .values.containerTag }}` |
| `{{ m_dataDir "x" }}/app.conf` in a Quadlet file | `./app.conf` |
| `secretEnv`, `secretMount` | write `Secret=name,type=env,target=DB_PASSWORD` yourself |
| `m_facts` | write the value into `values/<host>.toml` |
| Scripts, snippets, instances such as `server@site1`, `.kube`, `.build`, remote components | not supported |

Config files are in another directory afterwards: below `/etc/containers/systemd/quadkeeper/<component>/` instead of `/var/lib/materia/components/<component>/`. Look for the old path in your files, also in plain systemd units.

Keep the file names of units and the `VolumeName` and `NetworkName` in them. The containers then use the same volumes and networks as before.

A component can use a network that still belongs to Materia, so the order in which you move them is up to you. `validate` warns about such a network. Move the component that has the network last: taking it away from Materia affects every container on it.

Run `quadkeeper validate` until it has no errors.

## Move one component

1. Check that Materia's `planner.cleanup_volumes` is off, which is the default. With it, Materia deletes the volumes of a component you take away from it.
2. Back up the data of the component.
3. [Install quadkeeper](install.md) with the component in `hosts.toml`, but without the timer, and run `quadkeeper run`. The component has to be `pending` because of the existing unit. Any other reason is a mistake to fix first.
4. Remove the component from Materia's `MANIFEST.toml` and run `materia update`. It stops the service.
5. Run `quadkeeper run` at once. The service starts again, with its old data.
6. Check the application itself, not only `quadkeeper status`.

The service is down between steps 4 and 5. Download a large image before, with `podman pull`.

When the first component works, turn on the timer. Turn Materia's timer off when it has no components left.

## Go back

1. Remove the component from `hosts.toml`, push, and run `quadkeeper run`. Volumes and networks stay. If it was the last one, leave `components = []` and run `quadkeeper run --allow-empty`.
2. Add it to Materia's `MANIFEST.toml` again and run `materia update`.

This works as long as the application did not change its data in a way that the old version cannot read, so keep the image versions the same on both sides while you move.
