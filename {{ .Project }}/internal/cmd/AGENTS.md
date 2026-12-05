# Command Guidelines

Follow the [root guidelines](../../AGENTS.md) and the [module contracts](../modules/AGENTS.md) when generating API documentation or module registrations.

## Organization

- Keep each command in its own package under `internal/cmd/<command>`. Keep `main.go` limited to flags, calling the command, reporting errors and exiting.
- Put a generator's `run` function and orchestration in `generate.go`. Use behavior names such as `rewrite.go` for non-generation commands.
- Split implementation by responsibility within the same package. Use `source.go` for Go source loading, `analyze.go` for generic handler contract extraction, `schema.go` for schema inference and merging, and `render.go` for output serialization when those responsibilities warrant separate files. These are conventions, not required placeholders.
- Preserve cohesive behavior files such as `compile.go` and `output.go`. Keep `testdocs` generic (driven by `chi.Walk` route catalogs, generic handler AST/type analysis, and `docs_recorder` runtime traffic/reflection) without handler comments or module-specific supplements.
- Review files approaching 1,000 lines. Do not merge small cohesive files solely to reduce file count or introduce subpackages solely because a package has many files. Avoid generic `utils.go`, `helpers.go`, or `misc.go` files.
- Share generated-file diffing and atomic replacement through `internal/common/genfile`. Keep that package independent of generated configuration and business packages so configgen can bootstrap. Command-specific validation and stale-output deletion stay with the command.
- Keep seedcode independent: the scaffold hook removes it after initialization. Preserve its cross-file code mapping and existing file permissions.

## Documentation Generation

- Keep OpenAPI generation zero-annotation: discover routes and bound handler locations via `chi.Walk`, infer static parameters and typed schemas from handler AST, and merge runtime JSON projections captured under `-tags=docsrecord`.
- Exclude all development-only `/testing` and `/testing/*` endpoints (including `/pub/testing`) and `/docs` routes from generated OpenAPI specifications.
- Keep YAML rendering deterministic and separate from source/traffic analysis. Place serialization helpers in `render.go`.

## Verification

- Move tests with their implementations and keep filenames aligned. Keep full generation tests in `generate_test.go`; put focused parsing, schema and rendering tests beside those implementations.
- For structural refactors, render temporary projects with gRPC enabled and disabled. Run affected tests and compare generated configuration, module registries, protobuf bindings and OpenAPI against the pre-refactor output under the same configuration.
- Verify repeated generation leaves content unchanged. Exercise genfile creation, updates, unchanged files and output errors when modifying the shared writer.
