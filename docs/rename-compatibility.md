# Deployment checklist

Reinor uses operator-supplied addresses. The repository and releases contain
no personal deployment defaults. The examples use reserved DNS names.

## One-time migration for existing installations

Stop the affected process before moving its files. Keep the original private
state and the old unit disabled until verification. If both source and target
exist, stop and reconcile the two installations without overwriting either.

| Component | Existing deployments | Current layout |
|---|---|---|
| Gateway service | `rinomesh-gateway.service` | `reinor-gateway.service` |
| Linux user unit | `rinomesh-agent-linux.service` | `reinor-agent-linux.service` |
| Standalone binaries | `/opt/rinomesh-control/bin/rinomesh-gateway` | `/opt/reinor-control/bin/reinor-gateway` |
| Service account and token directory | `rinomesh-mcp`, `/etc/rinomesh` | `reinor-mcp`, `/etc/reinor` |
| Environment | `RINOMESH_*` | `REINOR_*` |
| Agent enrollment directory | `RinoMesh` | `Reinor` |
| Signer home | `rinomesh/signer` | `reinor/signer` |

Check an existing systemd unit before updating its executable. Run the following
read-only check with the installed unit name, then repeat after reloading
the edited unit. It prints variable names only and makes no changes.

```sh
python3 tools/migration/check_gateway.py rinomesh-gateway.service
```

Exit 1 identifies names to change. Exit 2 means verification is incomplete,
including when an `EnvironmentFile` supplies additional assignments. Exit 0
covers inline names only. Check for overrides and verify file access separately.
Keep the values of `AGENT_TOKEN_FILE`, `CONTROL_TOKEN_FILE`, `JOIN_DB` and
`LISTEN_ADDR` unchanged when moving them from `RINOMESH_` to `REINOR_`.
The listener is optional, but dropping a configured address may break ingress.

1. Set `REINOR_JOIN_DB` explicitly. Keep the existing registry and its adjacent
   state together, including OAuth clients, inventory, tasks, events, execution
   journal and transfers. If the previous installation relied on the temporary
   default, migrate the entire application state from its service namespace
   to a private persistent directory first. Never point an existing deployment
   at an empty registry. Fresh installations use the example environment file.
2. Set the token file paths, listener and issuer under their `REINOR_` names.
   Retain the service user's access to the same state and secrets. Do not
   regenerate credentials. Supervised installations retain their supervisor
   units, policies, executable slots and journals. The standalone updater
   targets only the new standalone unit.
3. For Agents, move existing `joined-*.json` files once, including pending
   enrollments, under `%LOCALAPPDATA%` on Windows or `$HOME/.config` elsewhere.
   Preserve permissions. The `run` command accepts an explicit `-credential-file`
   for a custom location. Check `reinor status -device YOUR_ALIAS` before
   starting the Agent. Do not start another enrollment to repair a missing file.
4. For the signer, move the existing private directory under `$XDG_CONFIG_HOME`
   (default `$HOME/.config`) or pass its actual path with `--home`. Do not run
   `init` again. OAuth and signed message domain bytes are protocol constants
   and stay unchanged in this rename.
5. Reload the appropriate service manager, start only the intended unit and
   verify device identity and connectivity. To roll back, stop the replacement,
   restore the saved paths and unit, then verify the same enrollment again.

## Before upgrading

- Gateway startup now requires a configured HTTPS primary origin.
  Keep the existing public issuer, owner token, join database and OAuth
  clients directory. Changing issuer requires registering and authorizing
  clients for the new issuer. Use separate state when deploying a new
  operator instance. Alternate entries use distinct client registries.
- For a fresh systemd installation, create the service account and install
  the reviewed binary and token files at the paths in the service unit.
  Copy `deploy/gateway.env.example` to `/etc/reinor/gateway.env` and supply
  the public origin. The sample uses a private StateDirectory. For an
  existing installation retain its actual state paths and permissions.
- On Agents the first join and temporary support require a trusted operator
  endpoint and an alias. No machine name is implicitly transmitted.
  The optional fallback IP is scoped to the selected WSS hostname on 443.
  Existing approved devices keep the same credentials and invocation.
- The Linux example now runs as a user unit. Windows startup and the
  updater use the same local Reinor directory and executable. Check paths
  and task arguments before installing either template. For Android, keep
  the boot configuration on device and populate it from the example.

## Verify

Test startup with disposable state, confirm discovery lists the expected
issuer and resource, then verify registration, consent and refresh.
Check agent status and one authenticated read-only call. Do not include
real URLs, screenshots, service logs or account identifiers in public reports.
