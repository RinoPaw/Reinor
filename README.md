# Reinor

[Capability contracts](docs/capabilities.md) · Use filtered `discover` to read input and output schemas, execution policy and error codes for each operation.

**Reinor is a personal tool for one owner. Breaking changes are expected. Only the current protocol and tools are supported.** See [development rules](AGENTS.md).

Reinor is a standalone **Model Context Protocol (MCP)** application for managing and executing tasks on enrolled personal devices. It is deliberately separate from the mesh, router, DNS, and proxy infrastructure.

**Boundary:** Yggdrasil, LAN, Tailscale, or a conventional HTTPS network may provide connectivity. Reinor does not implement the network itself, and the network must continue working if Reinor is stopped or removed.

[Capability tree, execution receipts and breaking changes](docs/capabilities.md) · [Device inventory, signed upgrades, Windows UI and browser setup](docs/managed-devices.md)

## What belongs here

- MCP tools and their authorization boundary.
- Device enrollment / owner approval and online-status tracking.
- Windows and Linux Agent command execution and their authenticated Gateway connections.
- [Android UI](docs/android-agent.md) on permanent Android Shell enrollments with automatic permission checks, native screenshots, foreground controls and event-driven waits. Use device.inspect for session diagnostics.
- Owner-authorized Windows desktop screenshot capture with Agent-advertised capability discovery; headless devices report explicit unavailability (see [desktop capture documentation](docs/desktop-capture.md)).
- [Direct file creation](docs/file-delivery.md) for generated text and binary files. Use `file.write_batch` for up to 32 files in one call and `file.fetch` for a public HTTPS download directly on a permanent device.
- Experimental owner-authorized binary file transfer (see [native file transfer](docs/native-file-transfer.md)).
- MCP OAuth integration and app-specific tests.

## What does not belong here

- Yggdrasil routing, peers or node configuration.
- ImmortalWrt/OpenWrt, DNS, Mihomo, OpenClash, Tailscale or Headscale configuration.
- Router backup files, proxy subscriptions, or credentials.

## Repository layout

- `cmd/gateway`: authenticated MCP server and device command dispatcher.
- `cmd/agent`: Windows/Linux client and enrollment flow.
- `cmd/signer`: experimental device-owner signature CLI.
- `internal/`: protocol framing, OAuth, registry and trust building blocks.
- `proto/`: wire protocol.

## Configure a deployment

Reinor has no built-in public server or device alias. All examples below
use reserved example domains. Supply your own values outside this repo.

- Gateway: set `REINOR_JOIN_DB` to the private registry path (keep the current path on upgrade). Set `REINOR_PUBLIC_ORIGIN` to your canonical HTTPS origin
  (DNS name only, no path or trailing slash). This also enables file v2.
  For MCP without file transfers set only `REINOR_MCP_ORIGIN`. If both
  are set, the latter selects the primary OAuth issuer. Request headers
  cannot change it. See [deployment settings](deploy/gateway.env.example).
- Agent: first enrollment needs a trusted origin and a device alias.
  Use `reinor join -gateway https://gateway.example.org -device workstation-demo`
  or set `REINOR_GATEWAY` and `REINOR_DEVICE` locally before `reinor join`.
  Explicit flags take priority. An existing device can resume a pending join
  with its saved endpoint. A mismatched target is rejected.
- After approval run **`reinor`**. If more than one enrollment exists,
  select it with `reinor run -device YOUR_ALIAS`. Normal startup reads the
  stored endpoint and does not register a new device. Token-file mode needs
  an explicit WSS URL and device alias or the same environment variables.
- Before upgrading, see the [deployment checklist](docs/rename-compatibility.md).
  Keep real device names, addresses, callback identifiers and deployment
  records out of the repository. See [private operator notes](docs/remote-operations.md).

## Concurrency and upgrades

Upgrade Agents before the Gateway. The Gateway requires Agents to report
their command capacity on connection. Each device defaults to four commands
with a separate file, capture and probe limit. See [task execution](docs/tasks.md)
for queue limits, cancellation and REINOR_COMMAND_SLOTS.

## Development

Go 1.25 or later.

```sh
go test ./...
go vet ./...
go build ./cmd/gateway
GOOS=windows GOARCH=amd64 go build -o reinor-agent.exe ./cmd/agent
GOOS=linux GOARCH=amd64 go build -o reinor-agent-linux ./cmd/agent
```

`go build ./cmd/gateway` builds a local binary; do not commit it. The project requires no Yggdrasil daemon or kernel networking features to compile or test.

## Downloadable releases

Windows 10/11 users can download versioned Agent packages from [GitHub Releases](https://github.com/RinoPaw/Reinor/releases). The Windows amd64 ZIP includes a reusable `Start-Temporary-Support.cmd` launcher: extract it, double-click it as a standard user, and approve the temporary request via Reinor. Never send someone a developer workstation binary as a release.

Release assets are built by [GitHub Actions](.github/workflows/release.yml) from explicit version tags on `main`, with `SHA256SUMS`. Publishing does not automatically deploy to existing clients or the Gateway. See [release and branch policy](docs/releasing.md). Windows 7 32-bit users need `reinor-win7-386.exe` from a current release. Historical previews lack the command slot handshake.

## One-time support for a friend's computer

The Agent supports `join -gateway https://gateway.example.org -temporary -device temp-demo`. Temporary requests require explicit approval, have a 10-minute pending window and a 1-hour approved lifetime by default; the friend can explicitly request any positive duration (e.g. `-temporary-duration 3h30m`). The ticket is consumed after the first connection. The friend closes the Agent to stop remote commands; the operator can also call `enrollment.revoke` using the request ID to invalidate the ticket and disconnect immediately. No enrollment file or startup service is created. See [temporary support security and workflow](docs/temporary-support.md). Existing permanent Agent enrollment remains unchanged.

## Optional Base64 command text

The `process.execute` operation accepts an optional boolean `base64` argument, defaulting to `false`. When enabled, `command` must be standard (padded) RFC 4648 Base64 encoding of a UTF-8 native shell command. Gateway decodes it before normal validation and dispatch. Both `process.execute` and `task.submit` accept up to 64 KiB (65,536 bytes) of decoded UTF-8 text, and invalid Base64, malformed UTF-8, and NUL bytes are rejected.

```json
{
  "device_id": "workstation-demo",
  "command": "R2V0LVNlcnZpY2UgTXlTUUw4MA==",
  "base64": true
}
```

This example invokes `Get-Service MySQL80` on Windows. Encoding is only a transport convenience; it does not encrypt, sandbox, anonymize, restrict or change the command's permissions. The tool must continue to be treated as a write-capable remote execution tool, regardless of the flag's value.

## OAuth for third-party MCP clients

Reinor's OAuth server supports dynamic registration for **any MCP client** with an HTTPS callback URI, including Gemini's `https://oauth-redirect.googleusercontent.com/r/...`, and loopback HTTP callbacks for local native applications. No platform-specific hostname or path allowlist is required.

Use `https://gateway.example.org/mcp` with automatic discovery at `https://gateway.example.org/.well-known/oauth-authorization-server`. The Gateway accepts `POST /register` with `redirect_uris` and optional `client_name`. Public clients must send `token_endpoint_auth_method` set to `none`. Confidential clients can select `client_secret_basic` (the RFC 7591 default when omitted) or `client_secret_post`. Registration returns the generated secret once. Store it securely. The registry keeps only its digest. The same authentication method is required for both code exchange and refresh.

For Gemini, try automatic registration first. If prompted for manual setup, register its exact displayed redirect URI and use the issued client ID and secret with the matching authentication method. Never enter the Gateway control token in an app's client secret field. Only enter it on the trusted Reinor consent page after checking the exact callback URL. Every client still requires S256 PKCE and owner approval.

Keep the issuer and registry paths unchanged during an upgrade. New clients that omit the method receive Basic credentials. Verify discovery lists all three methods, then run `go test ./internal/oauthlocal ./cmd/gateway` and check a new connection through consent.

## Operational compatibility

For optional independently authorized MCP ingress origins, see [MCP multi-entry pilot](docs/multi-entry.md). Existing deployments need not change their current issuer or URL.

## OpenAI Secure MCP Tunnel and MCP Events

The optional OpenAI tunnel listener shares the same Gateway as the public endpoint. Both expose seven webhook events. Authorized producers can use `event.publish` to report experiment outcomes or collaboration updates and `event.deliveries` to check receipts. See [setup and end-to-end verification](docs/openai-tunnel-events.md) for OAuth, retries, limitations and the Dot test.

The Agent executes PowerShell on Windows and `/bin/sh` on Linux, using the operating-system permissions of the Agent account. Reinor does not implement per-device privilege management; host sudo permissions remain controlled by the operating system. The MCP control surface must require authorization, restrict trusted clients, and never expose anonymous remote execution.

Keep live enrollment tickets, OAuth tokens, owner credentials and generated configuration **outside Git**, even for private repositories.

See [Linux Agent setup](docs/linux-agent.md) and [Android Agent setup](docs/android-agent.md).
