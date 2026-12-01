# CORE build identity wiring

The shared schema and validation contract are maintained in the [RenCrow_EcoSystem build identity specification](https://github.com/Nyukimin/RenCrow_EcoSystem/blob/main/docs/build-identity.md). This file only records CORE's local endpoint, CLI, and catalog artifact connections.

## Endpoints and CLI

The CORE health handlers expose `build` only when the request includes `?include_build=1`:

- `GET /health/live?include_build=1`
- `GET /health?include_build=1`
- `GET /health/ready?include_build=1`

The resident Board Studio exposes `GET http://127.0.0.1:18804/health/live?include_build=1` on the same listener as `/snapshot`. It uses the existing Studio `--token-file` bearer credential and loopback/no-Origin checks, and does not fetch the CORE projection when answering liveness. Its default response omits `build`.

All command entrypoints under `cmd/` accept `--build-info` as their sole argument and print the process snapshot as JSON before normal command work begins.

`cmd/rencrow-board-studio` listens on `127.0.0.1:18804` by default (`--listen`) and reads the CORE Viewer from `http://127.0.0.1:18790` by default (`--core`). `--token-file` supplies the Studio bearer credential; `--core-owner-token-file` (or `RENCROW_CORE_OWNER_TOKEN_FILE`) is only for the optional CORE owner data source.

## Catalog artifacts

| Artifact | Main package |
| --- | --- |
| `rencrow` | `github.com/Nyukimin/RenCrow_CORE/cmd/rencrow` |
| `rencrow-core-verify` | `github.com/Nyukimin/RenCrow_CORE/cmd/rencrow-core-verify` |
| `rencrow-core-migration-package` | `github.com/Nyukimin/RenCrow_CORE/cmd/rencrow-core-migration-package` |
| `rencrow-board-studio` | `github.com/Nyukimin/RenCrow_CORE/cmd/rencrow-board-studio` |

Ordinary local Makefile builds do not set `BuildID` or `BuiltAt`; those JSON fields remain empty and are treated as unknown. Use the owner CI build or the pinned Tools build identity helper for an authoritative stamped artifact. Existing `Version`, `Commit`, and `BuildDate` values remain available to the primary CORE CLI.

The GoReleaser release path requires GitHub Actions `GITHUB_RUN_ID` and `GITHUB_RUN_ATTEMPT`; it fails before building when either value is unavailable, so a local release invocation cannot produce an unstamped or retry-colliding release artifact.
