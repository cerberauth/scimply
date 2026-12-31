<div align="center">

# scimply

**A SCIM 2.0 server you configure instead of build.**

[![Join Discord](https://img.shields.io/discord/1242773130137833493?label=Discord&style=for-the-badge)](https://www.cerberauth.com/community)
[![Build](https://img.shields.io/github/actions/workflow/status/cerberauth/scimply/ci.yml?branch=main&label=build&style=for-the-badge)](https://github.com/cerberauth/scimply/actions/workflows/ci.yml)
![Latest version](https://img.shields.io/github/v/release/cerberauth/scimply?sort=semver&style=for-the-badge)
[![Coverage](https://img.shields.io/codecov/c/gh/cerberauth/scimply?style=for-the-badge)](https://codecov.io/gh/cerberauth/scimply)
[![GoDoc](https://img.shields.io/badge/godoc-reference-5272B4.svg?style=for-the-badge)](https://pkg.go.dev/github.com/cerberauth/scimply)
[![Stars](https://img.shields.io/github/stars/cerberauth/scimply?style=for-the-badge)](https://github.com/cerberauth/scimply)
[![License](https://img.shields.io/github/license/cerberauth/scimply?style=for-the-badge)](https://github.com/cerberauth/scimply/blob/main/LICENSE)

[Documentation](https://www.cerberauth.com/docs/scimply/) · [Quickstart](#quickstart) · [Deployment](#deployment-options) · [API](#api) · [Releases](https://github.com/cerberauth/scimply/releases) · [Community](https://www.cerberauth.com/community)

</div>

---

scimply is an open source [SCIM](https://scim.cloud/) server that lets identity providers such as Okta or Microsoft Entra ID create, update and deactivate users and groups in your application. It ships as a single binary or container image, is configured with a YAML file, and stores identities in your own database. No application code is required.

- [What is scimply?](#what-is-scimply)
- [Standards](#standards)
- [Deployment options](#deployment-options)
- [Quickstart](#quickstart)
- [API](#api)
- [Go library](#go-library)
- [Documentation](#documentation)
- [Developing](#developing)
- [Telemetry](#telemetry)
- [License](#license)

## What is scimply?

```
Identity provider  ──  SCIM over HTTPS  ──▶  scimply  ──▶  PostgreSQL, MySQL, MongoDB
(Okta, Entra ID, …)    + bearer token                      or another SCIM server
```

- **SCIM 2.0 endpoints** for users and groups, with filtering, sorting, pagination, PATCH, bulk, ETags and discovery
- **Your database**: PostgreSQL, MySQL/MariaDB or MongoDB, readable by your application, plus an in-memory store for development and CI
- **SCIM proxy**: put a SCIM 2.0 front end on an upstream SCIM 2.0 or 1.1 server
- **Operations**: static binary, distroless non-root image, graceful shutdown, structured logs, audit trail and OpenTelemetry
- **Embeddable**: the same server is available as a [Go library](#go-library)

The standalone server has limits worth knowing before you deploy it:

- Authentication uses static bearer tokens only. Put a gateway in front for OAuth 2.0 token validation or mutual TLS.
- It serves the `User`, `Group` and Enterprise User schemas. Custom resource types, extensions and mapping to existing tables require the Go library.
- Rate limiting and health check endpoints are not built in.

## Standards

| Specification | Title | In scimply |
|---|---|---|
| [RFC 7642](https://www.rfc-editor.org/rfc/rfc7642) | SCIM: Definitions, Overview, Concepts, and Requirements | Background and use cases |
| [RFC 7643](https://www.rfc-editor.org/rfc/rfc7643) | SCIM: Core Schema | `User`, `Group` and Enterprise User schemas |
| [RFC 7644](https://www.rfc-editor.org/rfc/rfc7644) | SCIM: Protocol | Endpoints, filtering, PATCH, bulk, sorting, pagination, ETags and discovery. `/Me` returns `501` |
| [RFC 6750](https://www.rfc-editor.org/rfc/rfc6750) | OAuth 2.0 Bearer Token Usage | Static bearer token authentication |

The later SCIM extensions are not implemented: [RFC 9865](https://www.rfc-editor.org/rfc/rfc9865) (cursor-based pagination), [RFC 9944](https://www.rfc-editor.org/rfc/rfc9944) (device schema) and [RFC 9967](https://www.rfc-editor.org/rfc/rfc9967) (security event tokens).

SCIM 1.1, which predates these RFCs, is handled through a conversion layer: the proxy store can talk to a 1.1 upstream, while serving 1.1 clients requires the Go library.

## Deployment options

scimply is self-hosted. Pick the option that fits your platform. Whichever you choose, serve it over HTTPS (with `server.tls` or a TLS-terminating proxy) and go through the [production checklist](https://www.cerberauth.com/docs/scimply/deployment/production/).

### Docker

Images are published for `linux/amd64`, `linux/arm64` and `linux/arm/v7` as [`ghcr.io/cerberauth/scimply`](https://github.com/cerberauth/scimply/pkgs/container/scimply) and [`cerberauth/scimply`](https://hub.docker.com/r/cerberauth/scimply). The image has no config file, so mount yours:

```sh
docker run -p 8080:8080 -e SCIM_TOKEN \
  -v "$PWD/scimply.yaml:/etc/scimply/config.yaml:ro" \
  ghcr.io/cerberauth/scimply serve -c /etc/scimply/config.yaml
```

See [Deploy with Docker](https://www.cerberauth.com/docs/scimply/deployment/docker/).

### Docker Compose with PostgreSQL

`scimply.yaml`:

```yaml
auth:
  type: bearer_token
  token_env:
    - SCIM_TOKEN

store:
  type: postgres
  postgres:
    dsn: "postgres://scim:change-me@db:5432/scimdb?sslmode=disable"
    auto_migrate: true
```

`compose.yaml`:

```yaml
services:
  scimply:
    image: ghcr.io/cerberauth/scimply:latest # pin a version in production
    command: ["serve", "-c", "/etc/scimply/config.yaml"]
    environment:
      SCIM_TOKEN: ${SCIM_TOKEN:?set SCIM_TOKEN}
    ports:
      - "8080:8080"
    volumes:
      - ./scimply.yaml:/etc/scimply/config.yaml:ro
    depends_on:
      db:
        condition: service_healthy
    restart: unless-stopped

  db:
    image: postgres:17
    environment:
      POSTGRES_USER: scim
      POSTGRES_PASSWORD: change-me
      POSTGRES_DB: scimdb
    volumes:
      - scim-data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -h 127.0.0.1 -U scim -d scimdb"]
      interval: 5s
      retries: 10
    restart: unless-stopped

volumes:
  scim-data:
```

```sh
SCIM_TOKEN=$(openssl rand -hex 32) docker compose up -d
```

### Kubernetes

With a database store, scimply is stateless and can run with several replicas. There is no official Helm chart: the [Kubernetes guide](https://www.cerberauth.com/docs/scimply/deployment/kubernetes/) provides `Secret`, `Deployment`, `Service` and `Ingress` manifests to adapt.

### Binary

Download the archive for Linux, macOS or Windows from the [releases page](https://github.com/cerberauth/scimply/releases). For example, on Linux x86_64:

```sh
curl -sSL https://github.com/cerberauth/scimply/releases/latest/download/scimply_Linux_x86_64.tar.gz | tar -xz scimply
./scimply serve -c scimply.yaml
```

Releases are signed with Sigstore cosign, see [how to verify a download](https://www.cerberauth.com/docs/scimply/installation/). To build from source, clone this repository and run `go build -o scimply ./cmd`.

## Quickstart

Run a server with the in-memory store using Docker. Data is lost when the container stops.

```sh
# write a minimal configuration
cat > scimply.yaml <<EOF
auth:
  type: bearer_token
  token_env:
    - SCIM_TOKEN
store:
  type: memory
EOF

# start the server
export SCIM_TOKEN=$(openssl rand -hex 32)
docker run -d --name scimply -p 8080:8080 -e SCIM_TOKEN \
  -v "$PWD/scimply.yaml:/etc/scimply/config.yaml:ro" \
  ghcr.io/cerberauth/scimply serve -c /etc/scimply/config.yaml
```

Provision a user the way an identity provider does:

```sh
# check the server capabilities
curl http://localhost:8080/scim/v2/ServiceProviderConfig \
  -H "Authorization: Bearer $SCIM_TOKEN"

# create a user
curl -X POST http://localhost:8080/scim/v2/Users \
  -H "Authorization: Bearer $SCIM_TOKEN" \
  -H "Content-Type: application/scim+json" \
  -d '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"bjensen","active":true}'

# find it
curl 'http://localhost:8080/scim/v2/Users?filter=userName%20eq%20%22bjensen%22' \
  -H "Authorization: Bearer $SCIM_TOKEN"
```

Deactivate it, using the `id` returned on creation:

```sh
USER_ID="replace-with-the-user-id"
curl -X PATCH "http://localhost:8080/scim/v2/Users/$USER_ID" \
  -H "Authorization: Bearer $SCIM_TOKEN" \
  -H "Content-Type: application/scim+json" \
  -d '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}'
```

Stop and remove the server with `docker rm -f scimply`. Next, [choose a store](https://www.cerberauth.com/docs/scimply/guides/choose-a-store/) and [connect your identity provider](https://www.cerberauth.com/docs/scimply/guides/connect-an-identity-provider/). All settings are listed in the [configuration reference](https://www.cerberauth.com/docs/scimply/reference/configuration/).

## API

Paths are prefixed by `server.base_path`, `/scim/v2` by default. With bearer token authentication, every route requires the token, discovery included.

| Method | Path | Description |
|--------|------|-------------|
| GET | `/scim/v2/ServiceProviderConfig` | Server capabilities |
| GET | `/scim/v2/ResourceTypes` | Supported resource types |
| GET | `/scim/v2/Schemas` | Schema definitions |
| GET | `/scim/v2/Users` | List users (supports filter, sort, pagination) |
| POST | `/scim/v2/Users` | Create user |
| GET | `/scim/v2/Users/{id}` | Get user |
| PUT | `/scim/v2/Users/{id}` | Replace user |
| PATCH | `/scim/v2/Users/{id}` | Patch user |
| DELETE | `/scim/v2/Users/{id}` | Delete user |
| POST | `/scim/v2/Users/.search` | Query via POST body |
| POST | `/scim/v2/Bulk` | Bulk operations |
| *(same for Groups)* | | |

### Filtering

Full RFC 7644 filter syntax:

```
GET /scim/v2/Users?filter=userName eq "bjensen"
GET /scim/v2/Users?filter=emails[type eq "work" and value co "@example.com"]
GET /scim/v2/Users?filter=active eq true and userType eq "Employee"
GET /scim/v2/Users?filter=not (userName eq "bjensen")
```

### PATCH

Full RFC 7644 §3.5.2 PATCH semantics:

```json
PATCH /scim/v2/Users/123
{
  "schemas": ["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
  "Operations": [
    {"op": "replace", "path": "active", "value": false},
    {"op": "add", "path": "emails", "value": [{"type": "home", "value": "home@example.com"}]},
    {"op": "replace", "path": "emails[type eq \"work\"].value", "value": "new@example.com"},
    {"op": "remove", "path": "members[value eq \"user-456\"]"}
  ]
}
```

## Go library

Go applications can embed the server as an `http.Handler`:

```go
package main

import (
    "log"
    "net/http"
    "os"

    "github.com/cerberauth/scimply/schema"
    "github.com/cerberauth/scimply/server"
    "github.com/cerberauth/scimply/store"
)

func main() {
    reg := schema.NewRegistry()
    reg.RegisterDefaults() // User, Group, EnterpriseUser

    srv, err := server.New(
        server.WithStore(store.NewMemoryStore()),
        server.WithSchemaRegistry(reg),
        server.WithBasePath("/scim/v2"),
        server.WithBearerTokens(os.Getenv("SCIM_TOKEN")),
    )
    if err != nil {
        log.Fatal(err)
    }

    log.Println("SCIM 2.0 server listening on :8080")
    log.Fatal(http.ListenAndServe(":8080", srv))
}
```

The library adds what the standalone server does not expose:

- [Connectors](https://www.cerberauth.com/docs/scimply/library/reference/connectors/) with table, column and collection mapping to existing database schemas
- [Server options](https://www.cerberauth.com/docs/scimply/library/reference/server-options/) and a [custom store](https://www.cerberauth.com/docs/scimply/library/guides/custom-store/) interface
- [SCIM 1.1 conversion](https://www.cerberauth.com/docs/scimply/library/guides/scim-1-1/) in the `v1/` package
- A [compliance test suite](https://www.cerberauth.com/docs/scimply/library/guides/compliance-testing/) to run against any SCIM server:

```go
import "github.com/cerberauth/scimply/compliance"

func TestMyServer(t *testing.T) {
    srv := startMyServer(t)
    compliance.RunSuite(t, compliance.SuiteConfig{
        BaseURL:    srv.URL + "/scim/v2",
        AuthHeader: "Bearer test-token",
    })
}
```

## Documentation

The documentation lives at [cerberauth.com/docs/scimply](https://www.cerberauth.com/docs/scimply/):

- [Installation](https://www.cerberauth.com/docs/scimply/installation/) and [getting started](https://www.cerberauth.com/docs/scimply/getting-started/)
- [Authentication and security](https://www.cerberauth.com/docs/scimply/guides/authentication-and-security/)
- [Observability](https://www.cerberauth.com/docs/scimply/guides/observability/)
- [Command line](https://www.cerberauth.com/docs/scimply/reference/cli/), [configuration](https://www.cerberauth.com/docs/scimply/reference/configuration/) and [API endpoints](https://www.cerberauth.com/docs/scimply/reference/api-endpoints/) references
- [Go API reference](https://pkg.go.dev/github.com/cerberauth/scimply)

## Developing

```sh
go test ./...
golangci-lint run ./...
```

Database connector tests run when `TEST_POSTGRES_DSN`, `TEST_MYSQL_DSN` or `TEST_MONGODB_URI` is set.

## Telemetry

The `scimply` binary collects anonymous usage data to help improve the tool. Nothing from your data is ever collected: no resources, IDs, filters, tokens, hostnames or request content.

- **Every command**: which command ran, the names (never the values) of the flags used, how it exited and how long it took, the CLI version, OS and architecture, basic resource usage, how often a command was mistyped (never what you typed) and whether it crashed (never the crash message). Interactive runs also include a random install and session identifier, the shell and terminal emulator you run it in (from a fixed list) and whether its output is piped; runs in CI are fully anonymous.
- **`serve`, at start**: how many configuration options are set away from their defaults, the store backend, the auth type, whether TLS is on, how long the server took to start, and which optional features are enabled (audit log, custom base path, OpenTelemetry export, auto-migration, SCIM 1.1 proxy). If it fails to start, a fixed reason (`config`, `store`, `auth`, `listen`, …), never the error message.
- **`serve`, while running**: the SCIM requests it serves, counted by endpoint (`Users`, `Groups`, …; custom resource types are "other"), HTTP method and status class, with their duration; failures by exact status code; and which list options clients use (`filter`, sort, pagination, `attributes`, `excludedAttributes`, `.search`), never their values.
- **`serve`, as a long-running process**: it is reported as one, not as a command: a start, a heartbeat every 15 minutes with its uptime and memory and CPU use, and a stop with why it stopped (shutdown, error or crash). The settings it runs with (store backend, auth type, TLS, custom base path, OpenTelemetry export, auto-migration, each as a fixed value such as `postgres` or `on`), the number of requests in flight at each heartbeat, and the requests it serves by route template (`GET /Users/{id}`, never the path or an ID) with their duration.
- **`serve`, at shutdown**: how long it ran and how many requests it served in total.

Programs that embed scimply's Go packages send nothing. You can opt out by passing the `--sqa-opt-out` flag, or by setting `DO_NOT_TRACK=1` (or `ARGVIO_DISABLED=1`).

## License

This repository is licensed under the [MIT License](https://github.com/cerberauth/scimply/blob/main/LICENSE) @ [CerberAuth](https://www.cerberauth.com/). You are free to use, modify, and distribute the contents of this repository for educational and testing purposes.
