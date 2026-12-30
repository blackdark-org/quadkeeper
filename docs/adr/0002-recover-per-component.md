# Recover per component

A component, not a commit, is the unit that is updated, checked and rolled back. One bad update then leaves all others alone, and rolling back means installing a saved copy of the rendered files, without checking out an older commit.

## Consequences

- A host can run a mix of commits. `status --json` shows the version per component.
- Services in the same component are rolled back together, even if only one failed. Split the component when that is wrong.
- Saved copies contain rendered secrets and need the same protection as the installed files.
