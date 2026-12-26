# Deployment checklist

Reinor uses operator-supplied addresses. The repository and releases contain
no personal deployment defaults. The examples use reserved DNS names.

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
