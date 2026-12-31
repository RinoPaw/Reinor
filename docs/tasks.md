# Asynchronous command tasks

The Gateway operation registry exposes task.submit (invoke), task.inspect
(query), task.list (query), task.output (query), and task.cancel (invoke). The three fixed MCP
tools are unchanged. Discover the task namespace to obtain current schemas
and revisions. Native equivalents remain in dual mode.

- Upgrade the Agents before switching the Gateway. Every Agent must send
  command_slots in hello (protobuf field 28). The Gateway rejects missing
  or out-of-range values before claiming a temporary ticket. device.list
  shows command_slots for each online device.
- REINOR_COMMAND_SLOTS on the Agent accepts 1 through 16 and defaults to 4.
  Commands and tasks share this limit. With two or more slots, async tasks
  leave one slot for interactive commands. File operations, file streams,
  desktop capture and capability probes each have a separate single slot.
- Up to 32 callers per device can wait for up to 15 seconds for admission.
  Queue overflow and wait timeout are distinct errors. Queued tasks remain
  pending and can be cancelled. Queue time does not consume execution time.
  No request moves to a new connection or retries after dispatch.
- Execution timeout: 1-3600 seconds, default 300. Synchronous commands
  remain bounded at 20 seconds. Both paths accept at most 65,536 UTF-8 bytes after optional
  Base64 decoding. Upgrade Agent and Gateway together, then rediscover.
  On Windows, scripts over 12 KiB are read as one UTF-8 script from standard
  input to avoid the process command-line limit. The script cannot reuse
  standard input for interactive prompts.
- Optional idempotency_key: use a fresh random 16-128 byte key for a new request; reuse it on retry. The same device, decoded command and timeout return the durable original task, even if the device is offline. A changed command or timeout with the same key is rejected. Keys are not stored in plaintext.
- States: pending, dispatched, running, succeeded, failed, timed_out,
  cancelled, unknown. Dispatched means attempting delivery. Running is
  reported only after Agent process start. A very short task may complete
  without a running snapshot.
- Agent sends cumulative stdout/stderr snapshots on start and at most once
  per second when changed. Each stream retains its first 1 MiB. task.inspect returns a preview of at most 64 KiB per stream. task.output reads the retained text in bounded Base64 pages with byte offsets, retained length, possible truncation and terminal EOF. This is bounded polling, not an unbounded log stream; task.output and persisted snapshots preserve the exact retained bytes, including invalid UTF-8. Text previews may replace invalid UTF-8. task.list omits output.
- task.cancel persists a cancellation request and signals the exact active
  task on its original Agent connection. The request is idempotent.
  Cancelled is recorded only if cancelled before dispatch or the Agent
  reports cancellation. A normal completion may win the race.
- Caller cancellation or a Gateway timeout sends cancel_task for the same
  command ID. The slot remains reserved until a terminal reply or disconnect.
  POSIX agents kill the command process group. Windows agents use taskkill
  /T /F with a direct-kill fallback. Detached descendants may survive.
- Metadata and bounded output persist in private JSON files under the
  join database path plus .tasks. Command text is not stored. No retention
  policy yet; logs can contain sensitive information.
- Restart or disconnect marks unfinished work unknown, preserves already
  persisted output, and never automatically replays commands.
- Offline queueing and cross-reconnect recovery
  are not implemented.

Deploy an updated Gateway and modern Agents before using async tasks.
Dynamic clients do not need a tool-list refresh.

## Bounded observation

Discover the new revisions of task.submit and task.inspect before calling them.
Both accept optional wait_ms (integer, 0–5000, default 0). This is a wait
for a terminal result after the initial submission or inspection, excluding
transport time, storage and any existing receipt reconciliation. It does
not set the job deadline or cancel the task. If the task is still active
when the wait expires, follow its task_id with task.inspect. Check the
returned status even when the tool call succeeded. Unknown outcomes
require verification, not a new submission.

Generate an idempotency_key before submission. On loss of the reply, a
retry using the same device, key, decoded command and timeout may change
wait_ms without starting another process. Both submit and inspect return
at most 64 KiB per stream, including retries. Use task.output for exact
retained bytes. Existing clients omitting wait_ms still return immediately.
Do not use this option for interactive screen control.

## Lost final responses

For permanent Agents advertising task.receipt.v1, task.inspect checks unresolved
tasks against the original Agent after reconnection. The Agent caches the last
eight terminal receipts in RAM for up to fifteen minutes, scoped to the
gateway, device and credential. A restart, eviction or mismatch can leave a
task unknown. Running commands still receive cancellation on disconnect.
No command is replayed. The device.inspect operation reports last contact,
heartbeat RTT, reconnects since Gateway start and the observed disconnect
category. These signals cannot establish the root cause of a transport loss.
