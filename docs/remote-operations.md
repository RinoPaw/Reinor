# Private deployment records

Keep the inventory, topology, host addresses, account names, credential
locations, access procedures and rollback notes in a private operations
store. Use synthetic names and documentation addresses in public examples.
The local `docs/private/` directory is ignored by Git.

Before upgrading, confirm an independent recovery channel is available.
Record the service account, enrollment and state locations privately.
Verify the correct deployment by checking local service health, authenticated
device status and one read-only operation. Keep credential material and
unredacted log output out of issue descriptions and build artifacts.

When retiring a device revoke its enrollment and its independent maintenance
access separately. Verify both are inactive without changing other devices.
