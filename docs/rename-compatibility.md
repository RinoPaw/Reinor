# Reinor deployment migration

Reinor is the sole application name. The mesh network is a separate project, Knoven.

The naming cleanup changes service identifiers, installation paths, environment variable names, build artifacts, credential locations, and cryptographic domain strings. Existing deployments have not been migrated by this source change.

Before rollout, migrate enrollment and token files without printing secrets, update unit files and launchers, rebuild all affected components, and validate connectivity. Changing the OAuth signing derivation invalidates previously signed tokens; reconnect the connector if required. Signature domains require coordinated signer and verifier upgrades. Preserve device IDs and enrollment records. Do not remove the previous installation until the replacement passes health checks.