# Own tool instead of a Materia fork

We ran a fork of [Materia](https://github.com/stryan/materia) and added retries, crash detection and rollback to it. Materia applies or rejects a whole source revision, while services fail one at a time. The added recovery features kept interfering with each other because of that mismatch. Recovery per component means replacing its planner, executor and run logic, so we start a new tool and reuse Materia's independent parts: systemd control, SOPS, Git and locking.

## Considered options

- **Keep the fork and rebuild its core**: about 9,700 of 35,000 lines would change, and every merge from upstream would conflict with them.
- **Use or extend podcd**: good recovery design, but it takes Kubernetes Pod manifests. Quadlet files, timers and one-shot jobs would need a new input model, planner and renderer.
- **k3s with Flux**: does most of this, for those willing to move to Kubernetes.

## Consequences

- The license is GPL-3.0, because we reuse Materia code.
- The language is Go for the same reason.
- We have to cover edge cases that Materia and podcd already solved. Their closed bugs are test ideas.

## Update, 2027-01-01

We did not copy Materia's code after all: a comparison with its source found no copied blocks. Systemd control, Git, SOPS and locking are our own code on top of libraries. The language and the license stay as they are.
