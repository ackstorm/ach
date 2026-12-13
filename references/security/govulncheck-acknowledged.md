# Acknowledged govulncheck residuals

**Date:** 2026-10-23
**Toolchain at acknowledgement:** Go 1.26.12 (`Dockerfile.devtools` + `go.mod` `toolchain` directive), `golang.org/x/net@v0.64.0`
**Scanner:** `govulncheck@v1.3.0` (pinned in `Dockerfile.devtools::GOVULNCHECK_VERSION`)
**Invocation:** `./scripts/dev.sh govulncheck ./...`

## Purpose

This file lists reachable advisories that have been reviewed and
explicitly acknowledged as accepted residual risk. The gate script
`scripts/govulncheck-gate.sh` enforces a **one-directional** rule: every
*reachable* advisory must have an acknowledged row below — a NEW
(unacknowledged) reachable advisory blocks `make security`.
A *cleared* advisory (an acknowledged row that no longer reaches) does NOT
block; the gate emits a NOTE asking you to prune the stale row to keep this
list honest. (With an empty list the behavior is identical to the old 1:1
match: zero reachable passes, any new one blocks.)

An empty list means the gate expects ZERO reachable advisories. Any
new reachable advisory must be:

1. Fixed by patching the dependency or stdlib, OR
2. Added below with a reviewer-approved justification.

## Acknowledged advisories (0)

_None._ The list is empty — the gate expects ZERO reachable advisories.

**Reachable count: 0.**

## History

- 2026-12-13: Bumped Go toolchain 1.26.11 → **1.26.12** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.12-bookworm`),
  `golang.org/x/net` 0.60.0 → **0.64.0** and `github.com/go-jose/go-jose/v4`
  4.1.4 → **4.1.9**. Clears `GO-2026-7037`, `GO-2026-7039`, `GO-2026-7049`,
  `GO-2026-7051`, `GO-2026-7052` (net/http, net/http/httputil and
  mime/multipart: excessive CPU or memory on crafted requests, an HTTPS-proxy
  HTTP/2 connection pooled under the wrong authority) and `GO-2026-6810`,
  `GO-2026-6812`, `GO-2026-6813` (go-jose: panics, stack exhaustion and denial
  of service on crafted JSON and JWKs), which a govulncheck DB refresh surfaced
  on PR #207's security job (not caused by it). Ack-list stays empty; gate
  expects 0.
- 2026-11-24: Bumped `go.opentelemetry.io/otel` (+ `sdk`, `trace`, `metric`,
  `sdk/metric`) 1.45.0 → **1.47.0**. Clears `GO-2026-6974`
  (AttributeValueLengthLimit bypass via U+FFFD runes), which a govulncheck DB
  refresh surfaced on PR #132's security job (not caused by it). Ack-list stays
  empty; gate expects 0.
- 2026-11-11: Bumped Go toolchain 1.26.10 → **1.26.11** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.11-bookworm`). Clears
  `GO-2026-6859` (net/http: HTTP/1 server crash from a MaxBytesReader header
  race), which a govulncheck DB refresh surfaced on PR #45's security job (not
  caused by it). Ack-list stays empty; gate expects 0.
- 2026-10-23: Bumped Go toolchain 1.26.9 → **1.26.10** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.10-bookworm`). Clears
  `GO-2026-6809` (crypto/x509: distrust compromised intermediate certificates),
  which a govulncheck DB refresh surfaced on PR #197's security job (not caused
  by it). Ack-list stays empty; gate expects 0.
- 2026-10-11: Bumped Go toolchain 1.26.6 → **1.26.9** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.9-bookworm`) and
  `golang.org/x/net` v0.58.0 → **v0.60.0** (which lifts x/crypto, x/sync,
  x/sys, x/term and x/text to their matching releases). Cleared twelve advisories a
  govulncheck DB refresh surfaced on PR #194's security job (not caused by
  it): `GO-2026-6599`, `-6600` (html/template), `-6603`, `-6605`, `-6609`,
  `-6610`, `-6611`, `-6612`, `-6613`, `-6617` (net/http + x/net/http2),
  `-6607` (crypto/tls ECH) and `-6608` (net/textproto). All reachable, all
  fixed upstream; `govulncheck ./...` now reports 0 reachable. Ack-list stays
  empty; gate expects 0.
- 2026-09-23: Bumped six Dependabot-flagged **indirect** dependencies —
  `google.golang.org/grpc` 1.83.1 → 1.83.2 (GHSA-2v4p-qf9q-27wj, high),
  `github.com/moby/go-archive` 0.2.0 → 0.3.0 (GHSA-hfg8-hc9c-6c3h, high),
  `github.com/google/cel-go` 0.27.0 → 0.29.0 (GHSA-gcjh-h69q-9w9g, medium)
  and the `go.opentelemetry.io/otel` sdk/otlptrace/otlptracegrpc set to 1.45.0
  (GHSA-8wmf-6v46-5gfg, low ×3). None of the six was ever **reachable** —
  govulncheck reported 0 before the bump and 0 after, so nothing was cleared
  from this list and nothing was added. Recorded because the file's
  Verification step was re-run: Dependabot gates on the declared version
  range, govulncheck on reachability, and the two disagree by design.
  Ack-list stays empty; gate expects 0.

- 2026-08-26: Bumped Go toolchain 1.26.5 → **1.26.6** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.6-bookworm`). Cleared seven
  stdlib advisories surfaced by a govulncheck DB refresh: `GO-2026-5026`,
  `GO-2026-5972`, `GO-2026-6088`, `GO-2026-6089`, `GO-2026-6090`,
  `GO-2026-6091` and `GO-2026-6218`. All fixed in go1.26.6; stdlib-only and
  independent of any first-party change. `govulncheck ./...` now reports 0
  reachable. Ack-list stays empty; gate expects 0.
- 2026-07-13: Bumped Go toolchain 1.26.4 → **1.26.5** (`go.mod` `toolchain` +
  `Dockerfile.devtools` pinned to `golang:1.26.5-bookworm`). Cleared
  `GO-2026-5856` (crypto/tls Encrypted Client Hello privacy leak), surfaced by
  a govulncheck DB refresh. Stdlib-only, independent of any first-party
  change. `govulncheck ./...` now reports 0 reachable. Ack-list stays empty;
  gate expects 0.
- 2026-06-03 (later): Bumped Go toolchain 1.26.3 → **1.26.4** (`go.mod`
  `toolchain` + `Dockerfile.devtools` pinned to `golang:1.26.4-bookworm`).
  This cleared all three stdlib advisories acked earlier the same day —
  `GO-2026-5037` (crypto/x509), `GO-2026-5038` (mime), `GO-2026-5039`
  (net/textproto). `govulncheck ./...` now reports 0 reachable. Ack-list
  emptied; gate expects 0.
- 2026-06-03: Acked three new stdlib HIGH advisories surfaced by a govulncheck
  DB refresh — `GO-2026-5037` (crypto/x509), `GO-2026-5038` (mime),
  `GO-2026-5039` (net/textproto). All fixed in go1.26.4; the toolchain was
  go1.26.3 and a bump (Dockerfile.devtools + `go.mod` `toolchain`) was tracked
  separately. These are stdlib-only, independent of any first-party change.
- 2026-05-21: Bumped Go toolchain to 1.26.3 (via `toolchain go1.26.3`
  in `go.mod`) and `golang.org/x/net` to `v0.53.0`. Cleared the only
  remaining residual (`GO-2026-4918` — HTTP/2 `SETTINGS_MAX_FRAME_SIZE`
  infinite loop in `x/net`).

## Verification

Re-run after any dependency bump or Go base change:

```bash
./scripts/dev.sh govulncheck ./... 2>&1 | grep -c '^Vulnerability'
# Expected: 0
```

If any advisory appears, fix it or extend this file with a
reviewer-approved row + justification before merge.

## Cross-references

- `scripts/govulncheck-gate.sh` — the wrapper that enforces this list
  one-directionally (new reachable advisories block; cleared rows only warn).
- `Dockerfile.devtools` — pinned `GOVULNCHECK_VERSION` + base Go version.
- `go.mod` — `toolchain go1.26.9` directive pins CI's Go runtime to
  match the devtools image.
