# Go UAA agent instructions

- Edit the generator inputs under `generator/` and the source model definitions when changing generated code. Run `make generate` from the repository root and commit the corresponding changes to `generated_*.go`, including generated tests.
- Review generated HTTP requests against the existing implementation. Preserve methods, paths, authentication, and headers such as `If-Match` unless the PR explicitly changes the request contract.
- Treat exported names, field types, and method signatures as public API. Document the consumer impact and migration steps for intentional breaking changes. Handle legacy JSON forms in the decoder while preserving the public Go types, as with string and array forms of `resource_ids`.
- Use `go.mod` as the source of truth for the published module path and minimum Go version. Treat a module-path change as a migration for downstream consumers such as UAA CLI.
- About a month after a new stable Go feature release, normally set the minimum Go version to the previous feature release (N−1).
- Run `make test` for the race-enabled Ginkgo suite. Run `make all` for the full contributor check.
