# Reinor

**Reinor is a personal tool for one owner. Breaking changes are expected. Only the current protocol and tools are supported.** See [development rules](AGENTS.md).

Reinor is a standalone **Model Context Protocol (MCP)** application for managing and executing tasks on enrolled personal devices. It is deliberately separate from the mesh, router, DNS, and proxy infrastructure.

**Naming:** **Knoven** is the private mesh-network project. **Reinor** is the network-independent device management and MCP application. The currently installed ChatGPT connector may still be displayed as **RinoCommander** until its connection title is updated.

**Boundary:** Yggdrasil, LAN, Tailscale, or a conventional HTTPS network may provide connectivity. Reinor does not implement the network itself, and the network must continue working if Reinor is stopped or removed.

## What belongs here

- MCP tools and their authorization boundary.
- Device enrollment / owner approval and online-status tracking.
- Windows and Linux Agent command execution and their authenticated Gateway connections.
- [Android UI](docs/android-agent.md) on permanent Android Shell enrollments with automatic permission checks, native screenshots, foreground controls and event-driven waits. Use device.health for session diagnostics.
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

Some internal identifiers, persisted paths, service names, and default deployment URLs still use historical RinoMesh names so existing deployed clients keep working. These are **application compatibility details**, not a dependency on the retired Rino-Network repository. A later change can make the OAuth public origin configurable without changing the current deployment implicitly.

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

The Agent supports `join -temporary -device temp-friend-mysql`. Temporary requests require explicit approval, have a 10-minute pending window and a 1-hour approved lifetime by default; the friend can explicitly request any positive duration (e.g. `-temporary-duration 3h30m`). The ticket is consumed after the first connection. The friend closes the Agent to stop remote commands; the operator can also call `revoke_temporary_session(request_id)` to invalidate the ticket and disconnect immediately. No enrollment file or startup service is created. See [temporary support security and workflow](docs/temporary-support.md). Existing permanent Agent enrollment remains unchanged.

## Optional Base64 command text

The MCP `execute_command` tool accepts an optional boolean `base64` argument, defaulting to `false`. When enabled, `command` must be standard (padded) RFC 4648 Base64 encoding of a UTF-8 native shell command. Gateway decodes it before normal validation and dispatch. Both `command.execute` and `task.submit` accept up to 64 KiB (65,536 bytes) of decoded UTF-8 text, and invalid Base64, malformed UTF-8, and NUL bytes are rejected.

```json
{
  "device_id": "rino-pc-joined",
  "command": "R2V0LVNlcnZpY2UgTXlTUUw4MA==",
  "base64": true
}
```

This example invokes `Get-Service MySQL80` on Windows. Encoding is only a transport convenience; it does not encrypt, sandbox, anonymize, restrict or change the command's permissions. The tool must continue to be treated as a write-capable remote execution tool, regardless of the flag's value.

## OAuth for third-party MCP clients

Reinor's OAuth server supports dynamic registration for **any MCP client** with an HTTPS callback URI, including Gemini's `https://oauth-redirect.googleusercontent.com/r/...`, and loopback HTTP callbacks for local native applications. No platform-specific hostname or path allowlist is required.

Use `https://xuhuaai.top/mcp` with automatic discovery at `https://xuhuaai.top/.well-known/oauth-authorization-server`. The Gateway accepts `POST /register` with `redirect_uris` and optional `client_name`. Public clients must send `token_endpoint_auth_method` set to `none`. Confidential clients can select `client_secret_basic` (the RFC 7591 default when omitted) or `client_secret_post`. Registration returns the generated secret once. Store it securely. The registry keeps only its digest. The same authentication method is required for both code exchange and refresh.

For Gemini, try automatic registration first. If prompted for manual setup, register its exact displayed redirect URI and use the issued client ID and secret with the matching authentication method. Never enter the Gateway control token in an app's client secret field. Only enter it on the trusted Reinor consent page after checking the exact callback URL. Every client still requires S256 PKCE and owner approval.

**Gateway upgrade.** Deploy the Gateway alone. Existing public registrations and device bindings stay intact. New clients that omit the method receive Basic credentials. Verify discovery lists all three methods, then run `go test ./internal/oauthlocal ./cmd/gateway` and check a new connection through consent.

## Operational compatibility

For optional independently authorized MCP ingress origins, see [MCP multi-entry pilot](docs/multi-entry.md). Existing deployments need not change their current issuer or URL.

The live deployment (as of 2026-10-29) uses `https://xuhuaai.top/mcp` as its authenticated MCP endpoint and `wss://xuhuaai.top/agent/ws` for outbound device Agent connections. These are configurable application endpoints at the hosting/proxy level; the MVP OAuth issuer currently defaults to this public domain. Moving Reinor source to a separate repository **does not** change the running Gateway or its enrolled Windows Agent automatically.

The Agent executes PowerShell on Windows and `/bin/sh` on Linux, using the operating-system permissions of the Agent account. Reinor does not implement per-device privilege management; host sudo permissions remain controlled by the operating system. The MCP control surface must require authorization, restrict trusted clients, and never expose anonymous remote execution.

Keep live enrollment tickets, OAuth tokens, owner credentials and generated configuration **outside Git**, even for private repositories.

## Migration notes

The project was extracted from experiments/rinomesh-mvp in RinoPaw/Rino-Network and maintained as RinoPaw/Hexveil before being named Reinor. The active Go module path is github.com/RinoPaw/Reinor.

This source-only rename retains the existing deployed service names, config, credentials and enrolled-device state. Read docs/rename-compatibility.md before any deployment changes.
The Linux Agent uses `/bin/sh -c` and has a systemd deployment documented in [docs/linux-agent.md](docs/linux-agent.md). The Windows Agent continues using PowerShell.
