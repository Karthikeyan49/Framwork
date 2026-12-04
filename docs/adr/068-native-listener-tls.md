# ADR-068: Native TLS for Framework HTTP listeners

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: R-019, API and operator HTTP listeners

## Context

Private service callers need verifiable HTTPS to the Framework API without a
TLS sidecar. The API serves business routes, health and readiness on one address.
ADR065's separate operator API already uses mandatory mutual TLS. Workers and
dispatchers have no inbound HTTP listener. The API exports metrics over outbound
OTLP. ADR013's loopback HTTP default still serves local development and private
backends behind a trusted TLS proxy.

## Decision

Enable native HTTPS on the API address by supplying a server chain and private
key. Use Go's `http.Server.ServeTLS` for ALPN HTTP/2 and HTTP/1.1. TLS 1.3 is
the default because it removes legacy cipher negotiation and gives modern
clients authenticated encryption with forward secrecy. For callers that need
TLS 1.2, the explicit `1.2` minimum allows only ECDHE with AES-GCM or
ChaCha20-Poly1305. The operator listener keeps a fixed TLS 1.3 minimum.

Refuse plaintext before routing. A redirect relies on an initial plaintext
request that may already carry credentials and can create uncertainty about
resubmitting writes. Single-port protocol detection would retain plaintext
exposure. Operators can still choose a separate trusted proxy with verified
upstream TLS or the existing private HTTP topology.

Load server files before binding. Check the opened key's owner-only Unix mode
and validate the leaf dates, certificate/key match and included certificate
encoding. Apply the same checks on rotation. Poll both paths every five seconds
so the same procedure works on Unix and Windows and can observe atomic file or
secret-volume replacements. Compare
file content hashes and publish only complete validated pairs via an atomic
pointer. A bad poll keeps the prior pair. The handshake rejects it if its leaf
has since expired. Session tickets are disabled so each new connection presents
the current leaf. Log fixed reasons and a structured expiry warning within 14
days, with no paths, PEM or peer handshake diagnostics.

An optional API client CA bundle enables Go's `RequireAndVerifyClientCert` on
every connection. The operator listener requires its own dedicated bundle and
continues to pass the verified operator identity to ADR065's routes. Client
trust is fixed at startup. Changing CA trust or the TLS floor requires restart.

## Consequences and threat model

Verified server TLS protects service traffic against network interception and
server impersonation when callers verify both the CA chain and hostname. A
dedicated client CA can also restrict which services establish a connection.
Tenant identity, authorization, audit and all storage contracts continue to use
their existing application boundaries. The TLS model relies on trusted
configured file paths, directory permissions, correct PKI issuance and a
synchronized clock. Windows deployments must enforce NTFS ACLs. Compromise of
the service host, operator files or a trusted CA is outside this boundary.
There is no automated issuance, client certificate revocation lookup or live
revalidation of existing connections. Remove trust through a restart and drain
connections when incident recovery requires it.

Healthy files incur one bounded read and hash per server file every five
seconds, with a 1 MiB limit per file and parsing only when bytes differ from the
active pair. New connections pay a full TLS handshake. Existing HTTP timeouts
and request admission still apply. No production handshake throughput or
large-client workload has been measured.

## Verification and recovery

Exercise real loopback TLS handshakes against generated fixtures for TLS floors,
cipher restrictions, HTTP/2, client trust, plaintext refusal and rotation.
The legacy HTTP probe is the negative control for opt-in behavior. Verify the
chosen deployment PKI, ACLs and probes in staging before cutover.

No migration is needed. Recover a failed reload by replacing the configured
files with a still-valid pair. To roll back API transport, reestablish trusted
proxy termination and private backend access, then restart with the TLS
settings removed and switch probes/callers to the proxy. Follow the
[listener runbook](../operations/R5_IDENTITY_DEPLOYMENT_RUNBOOK.md#native-listener-tls).
