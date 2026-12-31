# Capability contracts

Call `discover` with no filters. Its `tree` groups sorted action names by
object. Join an object and action with a dot, for example `ui.click`. The
`operations` index supplies the effect, output kind, requirements and revision.
Both views come from the same registered handlers. Platforms and backend
versions belong to provider diagnostics.

Filter by `namespace` or `operation` to obtain `input_schema`, `output_schema`,
`errors` and `execution`.
Include `device_id` for a snapshot of that provider. Only operations that
depend on a device have a provider state. A Gateway-local operation can work
while the target device is offline. An update without `device_id` addresses
the Gateway. With a device filter the provider describes the remote Agent.

| Provider | Interpretation |
|---|---|
| `ready` | Requirements met at observation time. The handler checks them again. |
| `unavailable` | A known condition blocks access, for example a locked desktop. |
| `unsupported` | The device lacks the required implementation or protocol. |
| `unknown` | Offline, heartbeat failure, expired session or stale feature observation. |

`device.capabilities` refreshes the Agent snapshot and returns `providers`
alongside the wire feature diagnostics. Feature observations expire after
five minutes. A new UI measurement on its own cannot renew unrelated
features. A change to a device's state affects the filtered catalog digest.
An operation revision covers the contract, including the execution policy.

## Reading an operation contract

For a complete leaf, call `discover` with `{"operation":"file.inspect"}`.
A namespace filter returns the same level of detail for every matching leaf.
The unfiltered index keeps the short `output` kind. Its revision covers the
full contract, including the response schema and the error catalog.

| Field | Meaning |
|---|---|
| `name`, `effect` | Use this name as `operation`. Send reads to `query` and actions to `invoke`. |
| `input_schema` | Schema for the inner `arguments` object. |
| `output_schema` | JSON Schema for the decoded first text block of a fresh non-error result. |
| `requires` | Device requirements, omitted if none. |
| `execution` | Budgets, deduplication and recovery. |
| `errors` | Object mapping stable execution error codes to short handling advice. |

For example, `file.inspect` requires a device ID and a path. Its output
schema requires an integer `size` and a string `sha256`. The text block
contains a JSON string such as the following after decoding.

```json
{"size":0,"sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}
```

Process a response in this order.

1. Read `structuredContent.execution`. On a Gateway duplicate
   (`structuredContent.duplicate`), only the earlier receipt is available.
   Browser-side duplicates are separate payload variants under `anyOf`.
2. Use `execution.state` and `execution.error_code` together. Look up the
   code in the leaf's `errors` object. For example, `NONZERO_EXIT` can
   accompany a valid command payload even if `isError` is false. Use
   `execution.recovery` when present. Raw error text is diagnostic only.
3. For an MCP error, inspect any available diagnostic text and partial
   results. For a fresh non-error response, decode `content[0].text`
   against `output_schema`. The schema describes the business JSON,
   excluding the MCP envelope and subsequent image blocks. A response may
   be an array, have nullable values or describe work still in progress.
4. On `OUTPUT_MISMATCH`, the Gateway discarded an invalid payload and
   recorded `unknown`. The effect may already have occurred. Check the
   target before continuing. The Gateway never repeats the action to
   repair a response.

Registration compiles both schemas. Use `operation.JSON[T]` with a Go
record for a typed result or declare the portable fields of a platform
response explicitly. Include known backend codes in the response contract.
The Gateway records declared codes only. Other errors are classified by
state as `REJECTED`, `FAILED` or `OUTCOME_UNKNOWN`. Discovery failures
before selecting a leaf, such as `UNKNOWN_OPERATION` and `STALE_TOOL`,
are transport-level signals to refresh the catalog. A cached tool call is
rejected before dispatch. For `STALE_TOOL`, read `execution.operation` and
`execution.recovery`, discover that operation and check the returned schema.
The structured `output.entrypoint` identifies `query` or `invoke`. Never
automatically replay an action.

## Event and inventory changes

Rediscover `device.list` and `device.inspect` after upgrading. Reconnect counts
exclude the first connection of each device in a fresh Gateway process.
Historical last-seen and disconnect times still survive a restart.

Discover `event.publish` and `event.deliveries` on the upgraded Gateway.
An accepted publication is queued or in flight. Use the receipt handle as
`event_id` to inspect webhook outcomes. Unmatched publications now fail with
a specific reason. A previous HTTP success is reported as `already_delivered`.
Inspect registration counts independently of history. See [event setup](openai-tunnel-events.md).

Rediscover `device.events` for observed disconnect reasons, reconnect downtime
and session replacements. An initial connection after gateway startup does
not establish downtime without a recorded disconnect. Filter by `device_id`
and `limit` (last 50 by default, up to 512, ordered oldest to newest).
Install the Gateway and Windows Agent together for click feedback. The
Agent wire format is unchanged. Rediscover operations after upgrade, including
file and process operations whose device ID guidance changed.

## Example

1. Discover `ui.observe` for the target device. Use `invoke` with its exact
   revision and `{"device_id":"phone-demo"}` to obtain the current foreground
   package, window, node references and state.
2. Discover `ui.click` and send its revision with the arguments below. Replace
   all placeholders, including the window ID, with the observed values. Use
   a new random request ID for each intended action.

```json
{
  "operation": "ui.click",
  "revision": "<revision from discover>",
  "arguments": {
    "device_id": "phone-demo",
    "package": "<observed package>",
    "window_id": 123,
    "state": "<observed state>",
    "ref": "<observed node reference>",
    "request_id": "<random URL-safe ID>"
  }
}
```

3. Read `structuredContent.execution` and the original MCP text and image
   blocks. With a lost response, query `execution.inspect` by the same
   `request_id`. Inspect the actual foreground again if uncertain. Never
   replay a click based on a timeout or a missing receipt.

## Interpreting execution

Each receipt contains `execution_id`, `operation`, `state`, `evidence` and
`elapsed_ms`. The optional `handle` identifies a task or transfer. The
optional `recovery` names the next operation to discover. A successful MCP
exchange may describe work still in progress. For `execution.inspect` the
text block contains the original receipt and the envelope describes the
lookup itself.

| State | Evidence and next step |
|---|---|
| `rejected` | Preconditions failed before the requested effect. Review the error and new observation. |
| `accepted` | The task was queued or a download started. Check progress. |
| `running` | A worker, transfer or update is active. Poll the owning subsystem. |
| `succeeded` | The operation's completion condition was met. A completed stage still needs a separate apply. |
| `failed` | A known failure, possibly after partial progress. Check file receipts, completed steps or exit status. |
| `cancelled` | Cancellation was confirmed. Revoking a transfer cannot undo a published file. |
| `unknown` | Outcome unverified. Check the original target before deciding how to continue. |

The budgets in `execution` apply independently. Queue wait, dispatch timeout,
worker timeout and maximum configurable worker timeout are in milliseconds.
A reply grace period can follow the dispatch budget. A missing budget means
the contract does not specify one. Elapsed time measures this call only.

| Deduplication | Where to recover |
|---|---|
| `request_id_24h` | Optional random `request_id` of 16–80 ASCII letters, digits, hyphens or underscores. Query `execution.inspect`. |
| `provider_request_id` | Browser writes use the Agent's durable journal. Inspect the selected tab or `browser.downloads`. |
| `idempotency_key` | `task.submit` accepts its own key. Follow the returned task ID with `task.inspect`. |
| `release_action`, `release` | Inspect the supervisor with `update.inspect` or the campaign through `update.rollout` without confirmation. |

An omitted key gives no Gateway deduplication guarantee. A keyed call reserves
its ID before handling. The same key, revision and typed arguments return
only a receipt with `duplicate: true`. Changed arguments, a different device
or a different operation yield `REQUEST_CONFLICT`. Active calls return
`running`. After a restart a claim without a final receipt returns `unknown`.
The receipt records the last reply, so follow a transfer with
`file.get_transfer` while the transfer exists.

The private directory beside the join database has suffix `.executions`.
Keep it across restarts. It stores hashes, execution IDs, outcome metadata
and server-generated handles. The Gateway excludes raw keys, arguments,
output bytes, URLs and images. Receipts expire after 24 hours. Cleanup is
lazy on subsequent journal activity. Missing, expired or unreadable records
cannot prove an action never ran. Use a single Gateway writer per directory.

## Release note for self-describing responses

This Gateway change revises every operation. Refresh the MCP tool list,
discard cached revisions and rediscover before dispatch. Old revisions
are rejected before the handler runs. Keep the existing receipt journal
and resolve outstanding keyed requests with `execution.inspect` before
issuing new actions. The Agent wire protocol and device enrollment are
unchanged. Verify a filtered discovery, a successful read, a rejected
stale revision and recovery of a receipt. The root index stays compact.

## Breaking upgrade

Update the Gateway, Agents and MCP clients together. Refresh native tool
definitions and rediscover all operation revisions. Existing device bindings
and authentication remain in place. No aliases are installed.

| Former operation | Current contract |
|---|---|
| `command.execute` | `process.execute` |
| `device.health`, `file.info`, `task.get`, `update.status` | `device.inspect`, `file.inspect`, `task.inspect`, `update.inspect` |
| `desktop.capture` | `screen.capture` for the full display. `window.capture` for a specific Windows window. |
| `ui.act` | `ui.click`, `ui.input`, `ui.key`, `ui.swipe` or `ui.batch`. Only batch steps carry `op`, with `tap` for a click. |
| `window.manage` | `window.list`, `wait`, `activate`, `capture`, `scroll`, `double_click`, `right_click` under `window`. |
| `browser.control` | `browser.open`, `tabs`, `select`, `observe`, `click`, `fill`, `wait`, `downloads`, `close` under `browser`. |

For window and browser calls, remove the former `op` argument and use the
leaf's own schema. Check the `provider` enum instead of the old discovery
boolean. The Agent's wire-level `supported` and `available` fields remain
separate backend observations.

Run `go test ./...`, `go vet ./...` and
`go test -tags integration -count=1 -timeout 180s ./tests -run TestLoopbackRollout`.
The last check uses a disposable signed rollout with a Gateway restart.
After deployment, discover the tree, probe an enrolled device, inspect a
harmless keyed command receipt and verify UI and browser state with the
[platform fixtures](managed-devices.md).
