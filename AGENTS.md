# quadkeeper

GitOps for Podman Quadlet on single hosts: installs files from Git, checks health, rolls back per component. Users are people running Podman services on their own Linux machines.

## Verify

`mise run check` green before every commit.
Change or remove a test only when the request changes its contract; otherwise ask before weakening, skipping, or removing it. Take expected values from `docs/design.md`, not the implementation. Report skipped or partial runs as such.

Tests, in this order:
- `internal/reconcile`: a whole run against real files and the simulated host in `internal/hosttest`. New behaviour starts here.
- `mise run e2e` (seconds, needs Docker): real systemd and Podman, root and rootless, on Fedora or with `E2E_OS=debian` on the oldest supported Podman. Run it after changing `internal/host`, `internal/hosttest` or how units are started, stopped or validated. CI runs it only on the release PR and by hand.
- Unsure what systemd or Podman does: find out end to end, then make `internal/hosttest` behave the same and test there. An end-to-end failure that no unit test shows means the simulation is wrong; fix that first.
- Keep an end-to-end test only for what the simulation assumes. Delete tests that another one covers.

CI time is a cost: after touching `.github/workflows/`, deps or the build, check the run's job timings.
New slow step → cache it (main saves, PRs restore, key on the lockfile), skip it by path, or run jobs in parallel. Pattern: https://github.com/BlackDark/agent-presets/blob/main/snippets/ci.yml

## Stack

Presets: https://github.com/BlackDark/agent-presets (aligned 2026-12-28; read `stack/core.md` or the relevant preset when choosing a new library/pattern or when asked to align with presets; bump the date after aligning).
Deviations: Go instead of Rust, GPL-3.0 instead of MIT: both chosen to reuse Materia code, which did not happen (`docs/adr/0001`).
SOPS is used as a library although it makes the binary five times larger (43 MB): hosts then need no second program, and decryption is not our code.
Own code instead of a library: the unit file parser (`internal/unitfile`), because go-systemd rejects lines over 2048 bytes, which systemd accepts.

## Map

- `docs/design.md`: the spec. Behaviour changes start there.
- `docs/comparison.md`: other tools, with the date they were checked. Verify a claim against their current code before repeating it, then update the date.

## Every change

Same PR, only what the change touches:
- tests for the changed behaviour
- `docs/design.md` when behaviour differs from it
- README when a user-visible feature changes

## Recovery logic

- A component has exactly one of the six states in `GLOSSARY.md`. A fix that needs a seventh state, or an exception for one combination: stop and ask. Interacting recovery features are why this project exists.
- Read health from Podman. systemd reports an unhealthy container only after the start timeout (`docs/design.md`, Health).

## Code style

- Reuse first: existing repo code → installed deps → stdlib/platform → propose an established library → own code (ask first; record under Stack).
- Code copied from another project keeps its copyright notice and names the source commit. Materia (GPL-3.0) and podcd (MIT) may be copied; FetchIt and syslet are AGPL-3.0, so take ideas only.
- Data in, data out: pure functions, side effects (I/O, time, randomness) at the edges and passed in.
- Expected failures are `error` values; panic for bugs only.
- Small units: split a file past ~400 lines, a function past ~60.
- Comments only for constraints the code can't show (workaround, external limit, invariant) or machine-read directives.
- Refactors keep behaviour and land in their own commit.

## Stewardship

Leave every touched area (functions, blocks, and docs your change edits) cleaner than you found it.
- Small fixes in the touched area: their own commit in the same PR.
- Whatever your change makes obsolete (code, flags, config, docs, deps) goes in the same PR.
- Larger problems: report them with `file:line` and a proposal; the PR stays on topic.

## Git

- Conventional Commits. One topic per PR.
- Commit type = what users notice, not files touched: `feat` something new they can do, `fix` something wrong got better, `perf` noticeably faster. Everything else (`refactor`, `docs`, `test`, `build`, `ci`, `chore`) neither releases nor shows up in the changelog.
- Release: merge the release-please PR. Its CI run waits for a maintainer's approval and is the only one with the end-to-end tests: publishing does not repeat them. If the binaries are missing afterwards: `gh workflow run release.yml -f tag=vX.Y.Z`.
- Merge: rebase when commits are logically separate and clean, squash otherwise.
- PR already merged → branch anew from `origin/main`, open a new PR.
- Force-push: `--force-with-lease` on own branches only.

## Boundaries

- `sudo`, system packages, global installs: the user runs them; ask with what and why.
- This repo is public. Host names, addresses, domains and details of private repos stay out of code, docs, issues and commits.
- Other projects' issues and PRs: link them from `docs/` only. A link in an issue, PR or commit message shows up in their tracker.
- Test containers: remove them when done.
- English everywhere.

## Agent skills

### Issue tracker

GitHub Issues (`blackdark-org/quadkeeper`) via `gh`. See `docs/agents/issue-tracker.md`.

### Triage labels

Default labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md` + `docs/adr/`. See `docs/agents/domain.md`.
