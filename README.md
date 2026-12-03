# PastureStack load-balancer-controller

PastureStack is an independent community effort to preserve, audit, and modernize the Rancher 1.6 ecosystem. It is not affiliated with or endorsed by Rancher Labs or SUSE.

This branch contains the compatibility runtime used by PastureStack Server to operate HAProxy load-balancer services. It is a GitHub fork of [`rancher/lb-controller`](https://github.com/rancher/lb-controller) and preserves the upstream Git history, authorship, dates, tags, Apache License 2.0 text, and copyright notices.

## Runtime image

The maintained runtime release for PastureStack HAProxy load-balancer services is `v0.9.38`. It uses HAProxy 3.5.0 with AWS-LC 5.15.0 and Lua 5.4.8.

```text
ghcr.io/pasturestack/load-balancer-service:v0.9.38
```

The image is intended to be managed by PastureStack Server, not started by itself:
the control plane supplies metadata, API credentials, service links, port rules,
and health-check configuration. Selecting this release does not itself upgrade
an existing Server installation or its load-balancer services.

The [release page](https://github.com/PastureStack/load-balancer-controller/releases/tag/v0.9.38)
provides the manifest digest, controller archive, SBOMs, checksums, and build
provenance. HAProxy links AWS-LC statically. Runtime tools such as curl
use Alpine's OpenSSL packages.

HAProxy 3.5.0 is the upstream 3.5 stable release, explicitly replacing the 3.4 LTS runtime in this version. Its source archive is pinned to
SHA-256 `0b020ef39f9dc4eaa1e27bbb66c857666bbf0564530153fe4adf66fd62924d6c`,
as published in the [upstream checksum](https://www.haproxy.org/download/3.5/src/haproxy-3.5.0.tar.gz.sha256).
The [upstream changelog](https://www.haproxy.org/download/3.5/src/CHANGELOG)
includes HTTP message handling, graceful-stop, TLS, and Lua fixes. AWS-LC is updated to 5.15.0 from its checksum-pinned upstream archive.
Lua 5.4.8, controller behavior, startup arguments and distribution OpenSSL remain
compatible; the private AWS-LC static link does not replace system TLS libraries.

Gorilla WebSocket uses the upstream crypto/rand mask-key fix at
`v1.5.4-0.20240701034025-d67f41855da4` (GO-2026-6278). The signed Alpine
rsyslog packages are updated to 8.2610.0-r1; logging startup and TLS remain
covered by the runtime checks.

## Compatibility

The controller accepts role-specific credentials when the orchestration engine supplies them:

- `CATTLE_ENVIRONMENT_ADMIN_ACCESS_KEY`
- `CATTLE_ENVIRONMENT_ADMIN_SECRET_KEY`
- `CATTLE_AGENT_ACCESS_KEY`
- `CATTLE_AGENT_SECRET_KEY`

It also accepts the generic `CATTLE_ACCESS_KEY` and `CATTLE_SECRET_KEY` pair used by older compatible control-plane paths. Role-specific values always take precedence. Secret values are never logged.

The HAProxy logging helper keeps its configuration under the standard `/etc/rsyslog.d` path and does not require a daemon PID file. Logging initialization is validated independently before HAProxy configuration is applied.

### Certificate renewal

For API-managed certificates, the controller checks only certificates referenced
by its load balancer every 30 seconds (or the configured certificate polling
interval). Changes to the certificate, private key, or chain schedule the normal
configuration apply queue, without requiring a service edit or restart.
Failed, incomplete, or ambiguous reads retain the running configuration and are
retried; failed configuration application uses the existing retry queue.
Certificate material stays in memory and is not logged. Mounted certificate
directories retain their existing polling behavior. The watcher stops with the
controller.

### Drain weight recovery

The controller records each backend's runtime weight before setting it to zero
for `target.drain`, including drains that already have zero active sessions.
After drain completion or timeout, a healthy endpoint still present in desired
metadata can recover its original weight even when its ID, IP, and generated
configuration have not changed. No reload is forced solely for this recovery.

Only weights changed by this controller are eligible. Existing zero weights,
manual MAINT/DRAIN, configured `disabled` or weight zero, and later same-process
or nondefault runtime overrides are preserved. Active drains follow a HAProxy reload; a completed
drain does not adopt an unexplained zero in a different HAProxy process. Recovery
ownership is process-local and is not reconstructed by guessing after a controller
restart.

Pending recovery retries every five seconds and after successful configuration
application. Runtime socket operations have a two-second deadline. A failed or
unverified weight change retains recovery ownership and produces an ERROR with
the endpoint, backend, and intended weight. Successful restoration is logged only
after runtime readback. A metadata target in `stopping` keeps desired weight zero
even when port rules are merged. This lifecycle zero retains recovery ownership
until the same endpoint returns to an eligible running state; an explicit user
weight zero or `disabled` remains protected. Across a HAProxy PID change, an
active drain is reapplied only to an unchanged configured initial weight, never
to a runtime custom weight observed in the replacement process.
If the desired configured weight changes while draining, recovery honors that
new configured weight instead of undoing the user's edit with the old snapshot.

A completed drain also retains
its saved weights through an observed stopping reload initialized at zero and a
subsequent running reload initialized at the current desired weight. Recovery
uses only the existing controller-owned drain source, honors desired edits, and
preserves manual zero, MAINT/DRAIN, and nondefault runtime overrides. This is not
general runtime-weight persistence across reloads or controller restarts. Source
tests cover this two-reload sequence; native lifecycle acceptance remains pending.
A new process's runtime weight equal to its configured initial weight is treated
as reload initialization; the state API cannot distinguish an identical manual
assignment. Authenticated API requests are pinned to the administrator's configured
origin, and initialization/PID diagnostics are control-safe without logging API
response bodies.

The backend state fields follow the [HAProxy Runtime API management contract](https://docs.haproxy.org/3.4/management.html#show%20servers%20state).

Protocol-critical `CATTLE_*` variables, `io.rancher.*` labels, metadata paths, API types, and provider identifiers remain compatibility interfaces. They do not represent PastureStack branding or affiliation.

## Build and test

The disposable build environment uses Ubuntu 26.04 and a pinned Go toolchain. The shipped runtime uses Alpine 3.24 with only the commands and libraries required by the controller and source-built HAProxy 3.4 LTS:

```sh
make ci
```

The build produces `ghcr.io/pasturestack/load-balancer-service:<version>`.
The obsolete Kubernetes bootstrap sidecar is not part of the maintained product.

The Go runtime uses Go Modules with a bounded dependency set. The
Rancher 1.6 API, event, and metadata wire contracts required by Server are
maintained as bounded internal compatibility packages instead of abandoned
third-party dependencies.

GitHub workflows run CodeQL plus the same module, race-test, govulncheck,
reproducibility, Trivy, SBOM, and image checks used for releases.

## Security and provenance

See [`ORIGIN.md`](ORIGIN.md) for the preserved upstream boundary and maintenance policy, [`COMPATIBILITY.md`](COMPATIBILITY.md) for the supported runtime contract, and [`SECURITY.md`](SECURITY.md) for reporting guidance.

The root [`LICENSE`](LICENSE) remains authoritative. PastureStack does not claim ownership of upstream work.

## October 2026 security maintenance

Maintained Go builds select the patched Go 1.27.4 compiler without raising the existing Go language requirement. Ubuntu build/runtime stages apply the checksum-pinned `ca-certificates 20260816ubuntu0.26.04.2` security package after their frozen APT baseline; the final trust store and installed version are verified. Release artifacts must pass the repository's existing checks before publication.
