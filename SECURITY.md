# Security Policy

## Supported versions

Nzovu is in its `0.x` series. Security fixes are made on `main` and shipped in
a new patch release; earlier releases are not patched.

| Version                  | Supported |
| ------------------------ | --------- |
| Latest `0.0.x` release   | ✅        |
| Earlier `0.0.x` releases | ❌        |
| ChronoQueue releases     | ❌        |

## Reporting a vulnerability

**Do not report security vulnerabilities through public GitHub issues,
discussions or pull requests.**

Report privately through GitHub's
[private vulnerability reporting](https://github.com/adrien19/nzovu/security/advisories/new)
form (**Security** tab → **Report a vulnerability**). Reports are visible only
to the maintainers.

Please include as much of the following as you can:

- The affected component (server, HTTP gateway, web UI, CLI, Go client,
  installers, release artifacts or container image) and version or commit.
- The deployment mode and relevant configuration (development or production,
  storage backend, TLS/mTLS, authentication, encryption key source).
- Steps to reproduce, a proof of concept, and the impact you observed.
- Whether the issue is already public or known to others.

Vulnerabilities in the Nzovu Python and TypeScript SDKs or the MCP server may
also be reported here.

## What to expect

- **Acknowledgement** within 5 business days.
- **Initial assessment**, including severity and whether the report is
  accepted, within 10 business days.
- **Fix target** after acceptance: 30 days for critical or high severity issues
  and 90 days for others. We will tell you if a fix needs longer.
- **Disclosure:** we coordinate disclosure with you and publish a GitHub
  security advisory with the fixed release. Reporters are credited unless they
  ask not to be.

## Scope

In scope: code in this repository and the artifacts built from it by the
release workflow (binaries, installers and the `ghcr.io/adrien19/nzovu`
container image).

Out of scope:

- Deployments running in development mode (`--dev`) or with production
  safeguards explicitly disabled, such as `--gateway-insecure`, disabled
  authentication or `ALLOW_LOCAL_ENCRYPTION_KEY_IN_PRODUCTION=true`.
- The sample applications under `examples/`.
- Vulnerabilities in third-party dependencies without a demonstrated impact
  on Nzovu; please report those upstream.

## Verifying releases

Release archives and container images carry signed build provenance
attestations. See
[Verifying release provenance](./README.md#verifying-release-provenance).
