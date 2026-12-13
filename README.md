# Go-Cinch Auth Layout

A Go authentication service scaffold with PostgreSQL, built on `net/http` and
[`go-chi/chi`](https://github.com/go-chi/chi).

Every generated project includes authentication, PostgreSQL support, embedded
migrations and the auth, user, role, action, usergroup, dictionary, metadata,
audit, mailtemplate and msg modules. These are required capabilities and cannot be excluded at generation
time. `database.migrate` in `conf/database.yml` controls whether migrations run
at startup; setting it to `false` retains the migration files and every module.

`conf/auth.yml` sets the authentication module path with `auth.path`, defaulting
to an empty root mount (`/info`, `/pub/login`, `/permission`). Set it to `/auth`
for prefixed endpoints. `SERVICE_AUTH_PATH` supports the same values, including
an explicit empty override; business module paths such as `/user` stay unchanged.
OpenAPI generation resolves the same YAML and environment value.

The `full` preset enables gRPC, Redis, tracing support and health checks. These
remain optional.
TOTP defaults to enabled when Redis support is included. Generating without Redis
also sets `auth.totp.enabled` to `false` in `conf/auth.yml`.

Stored TOTP secrets and verification state are encrypted with
`auth.verification.encryptionKey`, a random base64 32-byte key generated per
project and independent of `auth.session.jwt.key`; rotating the JWT key no
longer affects enrolled authenticators. In production, mount the key via
`auth.verification.encryptionKeyFile` (takes precedence) or
`SERVICE_AUTH_VERIFICATION_ENCRYPTIONKEY`.

`auth.testing.*` switches (fixed email/TOTP codes, the email queue endpoint and
captcha skips) only work when `server.env` is `dev`; startup fails if any is
enabled in another environment.

## Generate with Make

Clone the layout, then generate a project next to the cloned repository:

```bash
git clone https://github.com/go-cinch/chi-auth-layout.git
cd chi-auth-layout

make full PROJECT=my-service
```

The HTTP port defaults to `8080`. Set `HTTP_PORT` in Make or `http_port` in Scaffold
to choose another port.

Set `ENABLE_GRPC=false` to omit gRPC support:

```bash
make full PROJECT=my-service ENABLE_GRPC=false
```

This removes RPC adapters, clients, configuration, Proto generation and debug tools.
Tracing remains independent; its OTLP exporter can still bring indirect gRPC dependencies.

Use `OUTPUT_DIR` to select another destination:

```bash
make full PROJECT=my-service OUTPUT_DIR=/path/to/projects
```

## Initial Accounts

`ONLY_SUPER=true` (Scaffold: `only_super=true`) is the default: one super user,
one super role and no user groups. Set `false` for the original 8 users, 5 roles
and 3 groups.

```bash
make full PROJECT=my-service ONLY_SUPER=false
# Direct Scaffold equivalent: append only_super=false
```

This selects initialization data; existing databases and SQL retained by
`make local` with `DELETE_OLD_SQL=false` are unaffected.

## Regenerate the Local Demo

Credential preservation uses Python 3 and PyYAML. Install the helper dependency
in the Python environment used by `python3`:

```bash
python3 -m pip install -r scripts/requirements-local.txt
```

Missing dependencies abort before the existing demo is removed.

```bash
make local
```

This deletes the entire `../demos/auth` directory and generates fresh source for
the `auth` project on the selected HTTP port, removing obsolete packages and other local
files. It also works when the demo does not exist yet.
`HTTP_PORT`, `ENABLE_GRPC` and `ONLY_SUPER` select the same options as `make full`.
The [local debug script](scripts/local-debug.sh) supplies the separate workspace-specific ports
when generating Auth and a selected PC demo together.

`DELETE_OLD_SQL=false` is the default, so `make local` retains SQL for an
initialized database. It backs up the existing SQL before deleting the directory,
restores the original filenames and contents after generation, appends only new
migrations, then rebuilds the binary to embed the final SQL.

To replace the existing SQL with the newly generated SQL, explicitly run:

```bash
make local DELETE_OLD_SQL=true
```

`DELETE_OLD_CREDENTIALS=false` is a separate default: both SQL modes preserve
`auth.session.jwt.key`, `auth.session.jwt.issuer`, `auth.verification.encryptionKey`,
`auth.verification.encryptionKeyFile`,
`auth.totp.period`, `auth.challengeEncryption.privateKeyFile` and
`auth.challengeEncryption.keyId`. Existing values, including explicitly empty
paths, override the generated defaults; other fields receive the current template
defaults. Referenced key files inside `demos/auth` are backed up and restored with
their permissions, including paths supplied by the corresponding `SERVICE_`
environment overrides. Relative key paths resolve from `demos/auth`. External key
files remain in place and are never overwritten. Credential values are not printed.

Explicitly discard the old credential settings and use newly generated defaults:

```bash
make local DELETE_OLD_CREDENTIALS=true
```

This rotates the JWT key and the MFA encryption key, which makes existing TOTP
authenticators unusable; it does not reset the database. Retained factors require their original encryption key,
or an explicit migration/reset. The schema stores each binding's TOTP period;
`auth.totp.period` now only controls new enrollments (default `30s`). If generation or the final rebuild fails, the
previous SQL, authentication configuration, local key files and binary are restored
even with `DELETE_OLD_CREDENTIALS=true`; obsolete source files remain removed.
If credential restoration itself fails, the backup directory is retained and
reported for recovery.

The command does not reset PostgreSQL or Redis. With `DELETE_OLD_SQL=true`, an
existing database may need migration reconciliation before the service starts.

The **Sync Auth to Demos** workflow calls this same `make local` target.
Push-triggered runs use the Makefile defaults except `ONLY_SUPER=false` (so the
demo keeps its sample accounts). Manual runs can override
`DELETE_OLD_SQL`, `ENABLE_GRPC` and `ONLY_SUPER`; selecting `default` leaves
the corresponding Makefile setting in control.

## Generate with Scaffold

```bash
scaffold new https://github.com/go-cinch/chi-auth-layout \
  --output-dir=. \
  --run-hooks=always \
  --no-prompt \
  --preset=full \
  Project=my-service
```

Pass `enable_grpc=false` to omit gRPC with `scaffold new`.
Interactive generation can also adjust the HTTP port, timeout, Redis, tracing
and health checks. PostgreSQL and the business modules are always included,
including when no preset is specified.

## Brand Name and Domain

Set one `BRAND_NAME` value in both the auth and Vben frontend generators:

```bash
make full PROJECT=project-auth BRAND_NAME="this is my project"
# Direct Scaffold equivalent: append brand_name="this is my project"
```

The generator derives `This Is My Project`, `this is my project`, and
`this-is-my-project` for display text, lowercase text, and identifiers. Names
must start with an English letter and contain only English letters, digits,
spaces, hyphens, or underscores. Extra surrounding spaces are trimmed and
repeated separators are collapsed. The default is `go cinch`.

Set `BRAND_DOMAIN` independently of the display name:

```bash
make full PROJECT=zenwell-admin BRAND_NAME=zenwell BRAND_DOMAIN=zenwell.example
# Direct Scaffold equivalent: append brand_name=zenwell brand_domain=zenwell.example
```

Replace `zenwell.example` with your actual domain. The default is `go-cinch.top`.
Omitted or blank values use that default.
Use a bare domain (including subdomains if needed), without a scheme, port,
path or trailing dot. Surrounding spaces are trimmed and letters are lowercased;
invalid domains fail before project files are written. Use ASCII/Punycode for
internationalized domains. Both `make full` and `make local` accept this value.

| Generated value | Source |
| --- | --- |
| Production docs server | `https://<BRAND_DOMAIN>/api/<service-name>` |
| Development docs server | `https://dev.<BRAND_DOMAIN>/api/<service-name>` |
| Email sender | `no-reply@<BRAND_DOMAIN>` |
| Vben copyright company link in seed SQL | `https://<BRAND_DOMAIN>` |

The local docs server keeps its loopback address and selected HTTP port.
`make api` regenerates OpenAPI servers from `conf/http.yml`.
Email defaults are `host: "smtp.resend.com"`, `username: "resend"`, and
`password: ""`; set the API key after generation through `conf/email.yml` or
`SERVICE_EMAIL_PASSWORD`. The sender domain must be configured with your mail
provider. With email enabled, startup requires a non-empty password. For local
work without SMTP, set `SERVICE_EMAIL_SKIPDELIVERY=true` to complete queued
deliveries without sending, or set `SERVICE_EMAIL_ENABLED=false` to disable email.
`email.domain` is the optional NTLM authentication domain, not the
sender domain, so it stays empty.

Other brand-dependent values already use `BRAND_NAME`: the sender display name,
TOTP account label, login copy, copyright company name, and mail-template
HTML/text branding. Set `EMAIL_LOGO_URL` (Scaffold: `email_logo_url`) to replace
the mail-template logo URL with any `http(s)://` URL or `data:image/*;base64,...`
URI (defaults to `https://vben-antd-vue3-admin.go-cinch.top/logo.png`,
independent of `BRAND_DOMAIN`). The trusted email
unlink/recovery URLs remain explicit `email_unlink_url`/`email_recovery_url` inputs
because their frontend origin, route and hash mode depend on the deployment.
`make local` keeps its explicit local frontend URL defaults.

The generated metadata and dictionary seed SQL uses the same brand as the
frontend's bundled Chinese and English messages. `Project`, `service_name`, and
`module_name` remain independent service identifiers. This changes new projects,
not an initialized database; `make local` with its default `DELETE_OLD_SQL=false`
preserves existing SQL and seed data.

Run `make test-branding` to check names, domains, email defaults, valid JSON in
SQL, and invalid input rejection using temporary output directories.

## Generated Project

```bash
cd my-service
make gen
make tidy
make test
make run
```

Configuration is defined in `conf/*.yml`. Run `make config` when fields or types
change; configuration values are loaded at startup.

HTTP modules implement `modules.HTTPModule`; gRPC modules implement
`modules.GRPCModule`. Each provides a `New` constructor and a compile-time
interface assertion. `make gen` generates configuration, Proto bindings, module
registrations and OpenAPI; `make codegen` runs the compile-time generators
automatically before `build`, `test`, `lint` and `run`.

## Module Routing

Modules expose `HTTP() http.Handler` and construct a chi subrouter. The
application mounts each module under the `Name()` prefix. Business resource
paths use singular nouns: the `user` module returns `/user` from `Name()`,
including for collection routes.

OpenAPI generation is driven by `make docs` (also invoked by `make api` and `make gen`), which discovers routes via `chi.Walk`, analyzes handler inputs/outputs without code annotations, and merges runtime traffic and `DecodeJSON`/`WriteJSON` Go types captured under `-tags=docsrecord` into `internal/docs/openapi.yaml`. Do not edit generated files directly.

## Validate the Layout

```bash
make test
```

This validates the full preset and optional features disabled, both seed modes,
generation without a preset, post-generation hooks, invalid selectors and
dependency isolation. Every combination must retain auth, PostgreSQL, business
modules, migrations and the root font license.

## Environment Overrides

Environment variables use the `SERVICE_` prefix and uppercase YAML paths joined
with underscores. List indices start at **0**. For example,
`SERVICE_HTTP_DOCS_SERVERS_2_URL` overrides `http.docs.servers[2].url`:

```bash
SERVICE_HTTP_ADDR=:8083 \
SERVICE_HTTP_DOCS_ENABLED=true \
SERVICE_HTTP_DOCS_SERVERS_2_URL=http://127.0.0.1:8083 \
make run
```

Only existing scalar fields and list elements are overridden. Other fields and
list items remain intact. Nested lists use additional numeric segments; unknown
fields, negative/out-of-range indices and attempts to extend empty lists are
ignored. An explicitly empty variable replaces the value with an empty string.
Environment names preserve the YAML field spelling before uppercasing, so
`readHeaderTimeout` maps to `READHEADERTIMEOUT`.

`make api` uses these overrides when generating OpenAPI. At runtime the docs
endpoint uses the final configured server list, so the same variables also work
with a prebuilt binary. Restart the service after changing environment variables.
The Swagger target URL and the HTTP listening address are configured separately.

## Captcha font assets

Chinese captchas use Noto Sans CJK SC Medium (Noto Sans Medium), version 2.004,
with embedded 64x64 1-bit monochrome glyphs (64-glyph zlib chunks) and
antialiased scaling/rotation. Generated auth projects include
`POINT_CAPTCHA_FONT_LICENSE.txt` at their root, and their Docker images include
it in `/app`.

To reproduce the glyph data, install Pillow for Python, download
[NotoSansCJKsc-Medium.otf](https://github.com/notofonts/noto-cjk/blob/main/Sans/OTF/SimplifiedChinese/NotoSansCJKsc-Medium.otf),
then run:

```bash
python3 scripts/generate-captcha-glyphs.py /path/to/NotoSansCJKsc-Medium.otf
```

The generator checks the original font's SHA-256 before writing the data.
Add `--check` to verify reproducibility without modifying files. Python and
the original font are only needed to regenerate assets, not to build or run
the Go service.
