# GitHub workflows

## ci

Runs on pushes to `main`, on pull requests and by hand. The `test` job checks formatting, runs `go vet`, the tests with the race detector, and `govulncheck`; `make check` runs the same locally. The `image-builds` job builds the image without publishing it, so a broken `Containerfile` shows up before a release.

## privacy

Runs on the same triggers. It fails if a database, image, `.env`, key or `.tfvars` file is committed, and runs a gitleaks secret scan over the whole history. It can't recognise a real name: see `AGENTS.md`.

## image

Runs when a release is published, and pushes `ghcr.io/sander-skjulsvik/secret-santa` tagged with the release tag (e.g. `v0.1.0`). Real releases also move `:latest`; pre-releases such as `make test-release` don't. Go is the version in `go.mod`.

- `make release` creates the next `vX.Y.Z` (minor by default, `BUMP=patch` or `VERSION=v1.2.3` to choose), with notes from the PRs since the last release. It refuses if `main` is already released.
- Published images: <https://github.com/sander-skjulsvik/secret-santa/pkgs/container/secret-santa>

## Testing workflows locally

`make actions` runs them with [`act`](https://nektosact.com/installation/index.html).
