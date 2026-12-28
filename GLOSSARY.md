# quadkeeper

Keeps the Podman services on a host in line with what a Git repository describes, and recovers when an update fails.

## Language

**Component**:
A directory of files that is updated, verified, rolled back and configured as one unit. If two services should fail separately, they belong to different components.
_Avoid_: App, application, stack, project

**Service**:
A single systemd unit that belongs to a component. It has no update state of its own.
_Avoid_: Container, workload

**Instance**:
One installation of the tool acting for exactly one host user, root included. Instances share a repository but no state.
_Avoid_: Agent, node, server

**Version**:
The content of a component after rendering, including its secret values. A changed secret or value is a new version, even without a new image.
_Avoid_: Revision, release

**Run**:
One pass of an instance over all its components.
_Avoid_: Sync, reconcile, cycle

## Component states

**Ready**:
The version from Git runs and has been confirmed healthy.

**Unconfirmed**:
The version from Git runs and passed its first check, but has not yet been confirmed.
_Avoid_: Progressing

**Pending**:
The version from Git is not installed yet, because its files are invalid, its images cannot be downloaded, a dependency is down, or another component still owns one of its units.
_Avoid_: Waiting

**Rolled back**:
The version from Git failed and the last good version runs instead.
_Avoid_: Degraded

**Held**:
The version from Git failed and no last good version was put back, so a person has to act.

**Suspended**:
A person told the instance to leave the component alone.
_Avoid_: Paused, disabled

## Failure handling

**First check**:
The health check right after an update or a rollback, in the same run.

**Confirmation**:
The second health check, by a later run and after a minimum time. A version that passes it becomes the last good one.

**Wanted**:
The version Git describes now.
_Avoid_: Desired, target

**Installed**:
The version the instance last put on the host. Manual changes are undone towards this version.
_Avoid_: Current, active

**Failed**:
The version that failed last. It is not tried again until someone runs `retry` or another version has worked in between.

**Last good**:
The most recent version of a component that was confirmed healthy. It is the only version a rollback returns to.
_Avoid_: Previous, last applied

**Failure policy**:
A component's choice of what happens when its update fails: rollback or hold.

**Rollback**:
Returning a component to its last good files and images. Data the services wrote is never part of it.
_Avoid_: Revert, restore

**Hold**:
Leaving a failed component as it is, because an older version may not be able to read the data any more.
_Avoid_: Pause, freeze, suspend
