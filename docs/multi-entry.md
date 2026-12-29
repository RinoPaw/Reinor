# MCP multi-entry pilot

Set the primary issuer with REINOR_PUBLIC_ORIGIN or explicitly with REINOR_MCP_ORIGIN. An additional
entry is an independently configured HTTPS origin, not an alias silently
accepted by the primary OAuth server. Each origin uses its own client
registry, signing domain, resources, authorization codes and refresh/access
tokens; a client must register and authorize separately for each issuer.
The same single-owner approval and existing enrolled device registry apply. An alternate listener bind or runtime failure does not terminate primary access.
The primary owner bearer is not accepted directly by alternate entries.

The gateway adds optional dedicated loopback listeners via
`REINOR_MCP_ALT_ENTRIES` (JSON array of explicit HTTPS DNS origins and
unique numeric IPv4 loopback addresses). The listener, not Host or forwarded
headers, determines its OAuth resource and issuer. Proxy configuration must
route each exact public hostname exclusively to its configured listener;
reject unrelated hostnames and overwrite X-Forwarded-Proto with the verified
external scheme. The listener requires exactly one https value. Preserve TLS, OAuth validation,
and unbuffered MCP responses. Do not expose a listener directly.

Alternate listeners expose MCP, OAuth metadata/registration/consent/token,
health, and, when enabled centrally, the existing authenticated binary
transfer capability paths. Transfer URLs generated during an alternate
MCP request use the configured origin; their short-lived path and shared
transfer state are unchanged. They do not expose device enrollment or the
Agent WebSocket. The single gateway remains a shared point of failure.

## OpenAI Tunnel entry

`REINOR_OPENAI_TUNNEL` is a single-entry variant of the same mechanism
for OpenAI `tunnel-client` (see `docs/openai-tunnel-events.md`): one
JSON object `{"origin": ..., "listen": "127.0.0.1:<port>"}` with its own
OAuth issuer and registry. It differs from an alternate entry in one
respect only: its loopback listener does not require
`X-Forwarded-Proto: https`, because the peer is the local tunnel-client
process rather than a TLS-terminating proxy. Its `/mcp` route is still
OAuth protected, and the primary owner bearer token is not accepted on
it — register and authorize separately for the tunnel origin.

## Rollout acceptance

1. Keep the existing public entry and enrolled devices unchanged. Verify the
   new service on loopback using fresh test state and synthetic credentials.
2. Establish a direct domestic entry, a Cloudflare Tunnel pilot, and an
   independent secondary network entry; prove the secondary path does not
   share the failed ingress path. Do not disable existing access.
3. Verify DNS, TLS, discovery, registration, owner consent, PKCE, refresh,
   an authenticated read-only MCP operation, cross-issuer rejection,
   no unauthenticated dispatch, binary transfer, and interruption/reconnect
   behavior from actual domestic and overseas networks.
4. A different hostname is a different MCP resource: some clients require an
   additional connector connection or authorization. Do not silently replay
   a side-effecting request during failover. The primary issuer and existing
   OAuth registrations are not migrated or rotated in this pilot.
5. Do not claim gateway high availability: all listeners still share the
   same process and device registry. Runtime migration and independent
   production ingress changes need a separate readiness check.

## Single-core configuration

Set REINOR_MCP_ALT_ENTRIES on the Gateway, for example

```json
[{"origin":"https://mcp.example.com","listen":"127.0.0.1:18890"}]
```

Use a dedicated tunnel hostname with HTTP service http://127.0.0.1:18890
and HTTP Host header 127.0.0.1:18890. Allow only the routes listed above,
end the ingress rules with a 404, and never cache consent or transfer responses.
A DNS alias alone cannot select a listener. Register the new /mcp URL as a
separate connection. Direct and alternate clients see the same set of devices.
Changing the Gateway binary or entries requires a restart. Let active tasks
finish first. The enrolled Agent reconnects after the restart.

## Device connectivity

On an updated Agent, set REINOR_GATEWAY_FALLBACK_IP to the operator-verified
direct IPv4 or IPv6 address of the configured gateway, without a port. It can also be
provided at build time with -ldflags "-X main.gatewayFallbackIP=192.0.2.1"
(replace the documentation address). An explicitly empty variable disables
the fallback. Reissue the setting after an origin address change.

For the configured WSS gateway hostname on port 443, the Agent tries normal DNS and TLS for up to
5 seconds and, on failure, the configured IP for up to 9 seconds. Host, SNI,
certificate verification and enrollment identity stay bound to that hostname.
An explicit HTTPS proxy remains in control. Only configure this per Agent process. Clear it before switching gateways.
This covers WebSocket enrollment and reconnects, binary transfers and doctor.
No HTTP status or completed handshake triggers request replay. Redirects are
refused. A fallback connection is logged without credentials. This only
addresses name resolution or routing to the same server. It cannot recover
a failed gateway, an invalid origin certificate or a sleeping device.
