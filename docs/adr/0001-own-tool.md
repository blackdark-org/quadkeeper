# Own tool instead of an existing one

Services fail one at a time, so recovery has to work per component. A tool that applies or rejects a whole commit cannot do that without replacing its planner, executor and run logic.

## Considered options

- **Use or extend podcd**: good recovery design, but it takes Kubernetes Pod manifests. Quadlet files, timers and one-shot jobs would need a new input model, planner and renderer.
- **k3s with Flux**: does most of this, for those willing to move to Kubernetes.

## Consequences

- We have to cover edge cases that podcd already solved. Its closed bugs are test ideas.
