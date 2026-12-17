# Agent Guidelines

- Commits: before every commit, verify that both author and committer are `GoBobr <2378876+GoBobr@users.noreply.github.com>` (never `Leonid Butenko`). Check with `git config user.name`, `git config user.email`, and `git log -1 --format='%an <%ae> | %cn <%ce>'`; if they do not match, set the repository-local identity (`git config user.name GoBobr` and `git config user.email 2378876+GoBobr@users.noreply.github.com`) and fix the commit before proceeding.
- Spec changes go through OpenSpec (propose -> apply -> archive); openspec/specs is the source of truth for behavior. Update docs/docs when behavior documented there changes. Never edit openspec/specs directly outside a change.
- When adding new functionality, make sure it has enough test coverage, and doesn't break existing unit tests.
- Releases: never build or push Docker images locally. Pushing a `vX.Y.Z` git tag triggers the GitHub Actions workflow that builds and publishes the `gobobr/...` Docker Hub images and creates the GitHub release automatically; just tag and push the tag after the commit is on main.
