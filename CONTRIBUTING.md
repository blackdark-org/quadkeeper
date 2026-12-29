# Contributing

Requires [mise](https://mise.jdx.dev). Repo conventions and CI presets: [agent-presets](https://github.com/BlackDark/agent-presets).

```bash
git clone https://github.com/blackdark-org/quadkeeper && cd quadkeeper
mise install
mise run check
```

## Pull requests

- `mise run check` green before you push.
- After changing `internal/host`, `internal/hosttest` or how units are started, stopped or validated, run `mise run e2e` too (needs Docker). CI does not run it on pull requests.
- Conventional Commits; one topic per PR.
