# MCP multi-entry pilot

The existing production origin remains `https://xuhuaai.top`. An additional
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
reject all unrelated hostnames and preserve TLS, the existing OAuth validation,
and unbuffered MCP responses. Do not expose a listener directly.

Alternate listeners expose MCP, OAuth metadata/registration/consent/token,
health, and, when enabled centrally, the existing authenticated binary
transfer capability paths. Transfer URLs generated during an alternate
MCP request use the configured origin; their short-lived path and shared
transfer state are unchanged. They do not expose device enrollment or the
Agent WebSocket. Device-side failover and the single gateway itself remain
separate reliability concerns.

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
