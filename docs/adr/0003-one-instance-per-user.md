# One instance per user

Each user whose services are managed runs their own instance, root included. A bug or a leaked secret stays within that user, and rootless setups need no root process.

## Considered options

- **One root instance for all users**: one status and the ability to create users, but whoever can push to the repository gains root, and one process holds every user's secrets.
- **A root instance that directs user instances**: central control with separation, at the price of a protocol between them.

## Consequences

- Status is per user, and components of different users cannot depend on each other. A service that needs something from root checks for it when it starts.
- State records the user, so the root instance can be added later.
