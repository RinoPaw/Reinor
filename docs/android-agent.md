# Android ARM64 CLI Agent (Termux-first)

The existing Reinor Gateway accepts Android agent identities and uses the same
outbound WSS and owner-approved `join` protocol as Windows/Linux. The single binary embeds an optional UI bridge. Ordinary shell, file and task
operations work without the bridge.

## Foreground UI

A permanent enrollment running under Android Shell (UID 2000) automatically
offers foreground UI, screenshots and input to authorized controllers. Treat
enrollment as permission to access the screen and interact with apps. Run
under an ordinary app UID for terminal-only use. The Agent does not invoke
su, request root, or start the bridge for temporary sessions. Older builds
could use su from within Termux. This build only uses its existing identity.

On connection and capability refresh, the Agent reads the Android Shell
permission grants without capturing pixels, reading nodes or injecting input.
The gateway requires `ui.v3` for Android UI. Upgrade Gateway and Android
Agent together, reconnect and refresh discovery, including device.list,
device.capabilities and the UI operations. Discard all prior states and
references. A previous protocol returns `UI_PROTOCOL_MISMATCH` with required
and advertised versions and an upgrade hint. When the Gateway masks an
incompatible feature, device.list and device.capabilities show effective
`capabilities` alongside `advertised_capabilities` and `ui_problem`.
Windows desktop capture is independent.

Inspect the Agent diagnostics in `device.capabilities`. The wire IDs include `ui.observe` for the accessibility
tree, `ui.capture` for screenshots, `ui.input` for node actions (text and
selector taps), and `ui.inject` for coordinate gestures and key events.
Each feature identifies its `backend`. Startup evidence is `estimate`,
including PERMISSION_UNKNOWN. An actual success or permission denial records
`observed` evidence and `verified_at` in the running Agent. UI replies update
the Gateway cache for that connection. Device-scoped discovery exposes
`details.ui_features`. A denied gesture does not disable tree access or node
actions. Availability on ui.batch means that its protocol is routable. Check
the backend evidence separately. A later successful action clears its denial.
Shell command results never establish UiAutomation permissions. No test
gesture runs on connection or refresh.

Use `reinor-agent ui-doctor` with no active bridge to check the Android
connection without interacting with the screen. This launches an independent
probe with fresh estimates. Read device.list for live operation evidence. The bridge starts on demand
and exits on disconnect or after one minute idle.

## Foreground interaction

Upgrade Gateway and Android Agent together and rediscover the tools. This
release removes the separate tap, input, swipe, key and wait endpoints.
Use `ui.click`, `ui.input`, `ui.key` or `ui.swipe` for a single action with fresh state. [Capability contracts](capabilities.md) shows an example. The following steps illustrate the batch interface.

1. Invoke `ui.observe` with `{"device_id":"phone"}`. It returns the foreground
   package, window_id, a state fingerprint and up to 450 visible nodes. For
   a JPEG add `screenshot:true`. Use physical pixels for gestures. Scale JPEG
   coordinates by physical_width/width and physical_height/height.
2. To follow changes without repeated trees, send the last state as `since`.
   Optional `wait_ms` waits on the device for up to 10 seconds. Unchanged
   replies omit nodes. Explicit screenshots are always fresh. Specify
   `wait_text` or `wait_id` to wait for a particular node. Combining a selector
   and `since` requires both the target and a change.
3. Invoke `ui.batch` with the observed package, window_id and state. For example,
   given a two-page test form within the same window, substitute its exact state.

```json
{
  "device_id": "phone",
  "package": "dev.example.form",
  "window_id": 7,
  "state": "<state from ui.observe>",
  "steps": [
    {"op":"tap","text":"Next","wait_gone":"First page","wait_text":"Preview"},
    {"op":"tap","text":"Preview","wait_id":"dev.example.form:id/summary"}
  ]
}
```

A single step supports tap by exact text/resource_id or x/y, input by selector
and value, swipe with x/y, to_x/to_y and duration_ms, or key BACK, HOME or
ENTER. Plans of 2–4 steps require selectors and an explicit wait condition
before every dependent step. Total wait budget is 10 seconds, default 2 seconds
per step. A change must settle for at least 80 ms. The Agent rechecks the
expected tree before each action and stops on a mismatch, incomplete tree,
ambiguous target, cancellation, deadline, package change or window change.

Read `completed`, `status`, `step_ms` and the final `observation`. A changed
tree alone does not prove the desired business outcome. Use a specific
postcondition. On `accepted_unconfirmed`, `unknown` or lost transport, inspect
the screen again. Never replay a plan automatically. Previously completed
actions are not undone. HOME and BACK may leave the expected window.

The fingerprint covers the redacted accessibility tree, package and window.
It cannot detect pixel-only changes or content omitted by the accessibility
service. Use `screen.capture` for a standalone JPEG. Password nodes omit values
and reject selector actions. Images and ordinary nodes may contain private data.
No background screen recording or model service is required.

### Same-window updates and text readback

For a transition, set `wait_gone` to an exact visible old title. It must
exist before dispatch, then disappear while `wait_text` or `wait_id` matches.
Use a specific new title when possible. Confirm the old label is actually in
the observed nodes. A WebView may expose page controls and omit the heading.
In that case use the observed page number, or use a separate visual step if
no page-specific label is available. An absent old label returns
`OLD_LABEL_NOT_FOUND` before dispatch. An old title disappearing into a
loader with a persistent button cannot prove that new content is ready.
Add `"screenshot":true` to the plan for one final full JPEG on success or
a final-step wait timeout in the same window. Use the observation's physical
and encoded dimensions. The tree and JPEG are sequential samples. Capture
failure preserves the completed count. Check `observation.screenshot_error`.
`step_ms` includes device execution and waiting, `wait_ms` contains the
feedback portion of each returned step and `elapsed_ms` spans the device plan.
Measure MCP round-trip time separately at the caller.

A node `ref` binds its path, package, window, bounds, flags and complete
value, including the tail beyond the preview. Select by `ref` or combine
`class`, `focused:true`, `editable:true` and exact text/id filters. A single
match is required. Example for an editor with duplicate blank labels:

```json
{"op":"input","class":"android.widget.EditText","editable":true,"focused":true,"value":"Example"}
```

On Android 14 and newer the bridge clears its UiAutomation node cache before
an observation or action, and when a feedback poll gets no event or candidate.
This only refreshes reads. By default any tree change stops dispatch. On a same-window `STALE_STATE`,
inspect the returned observation. Only the first selector step may supply
`dynamic_ref`, copied from one other passive text leaf such as a countdown.
This requires a target `ref` and a newly satisfied wait condition. The bridge
substitutes the old digest of that one leaf for comparison only. Its geometry,
path and non-text properties as well as every other node must still match.
No clock detection is automatic. Never select a page title, status or other
meaningful text as the changing leaf. Keys, coordinates, swipes, region
comparisons and later steps keep strict state checks. Nothing is replayed.

```json
{"op":"tap","ref":"<button ref>","dynamic_ref":"<timer ref>","wait_gone":"First page","wait_text":"Preview"}
```

Text previews contain at most 256 Unicode code points. Check `text_length`
and `text_truncated`. Invoke ui.observe with device_id, package, `read_ref`,
`offset` (default 0) and `limit` (default 256, maximum 1024). Append
`segment.text` and advance to `segment.next_offset` until `segment.done`.
A changed reference returns STALE_REF. Discard partial text in that case.
The read is exclusive with screenshots, waits and since. Password values
are never read or referenced. References are opaque and should stay private.

Run `go test ./internal/ui ./cmd/gateway`, then the disposable emulator
workflow. Verify a mixed-version list, a rejected then restored backend,
a ticking label with a fixed target, an 800 ms delayed transition, and a
multi-segment edit including a change beyond the preview. After upgrading
a handset, repeat on a disposable native form and a WebView with a keyboard
and floating window. Check zero dispatch on changed geometry and one dispatch
on an unconfirmed transition. Keep screen content out of diagnostic logs.

### Visual feedback for a single tap

Upgrade the Android Agent and Gateway together, then refresh discovery.
The Gateway requires the Agent to advertise `ui.visual.v1` before dispatch.
Ordinary plans use tree confirmation, with an optional final image. For an image-only page, add
these fields to a fresh `ui.batch` request with device, package, window and state:

```json
{
  "steps": [{"op":"tap","x":540,"y":1700,"wait_ms":2500}],
  "wait_region": {"left":40,"top":420,"right":1020,"bottom":700}
}
```

Replace the example coordinates using the observed physical display. Right
and bottom are exclusive. Choose a rectangle at least 16 by 16 pixels around
the changing content. Exclude clocks, animated controls and button highlights.
For selection verification use the option itself. Do not combine with
text/id waits or another step. The default wait is 2000 ms (300..10000).

This opts into local screenshots and sends the **full final JPEG** (up to
720 px wide) alongside the observation. The Agent checks the original tree
and window, dispatches once and samples the region at least 120 ms apart.
A channel delta over 24 counts as a changed sample. Two samples must each
differ from baseline by at least 1% and differ from each other by less
than 0.3%. The budget starts after dispatch feedback. An in-flight capture
can finish after the deadline. Inspect elapsed_ms for total time.

- `region_changed` confirms a stable visual difference only. Inspect the
  screenshot for the intended result. A stable loading screen can also match.
- `accepted_unconfirmed` with `VISUAL_TIMEOUT` reports zero confirmed steps
  and includes the last valid frame when available. Never repeat blindly.
- Window or display changes stop observation and discard image data.

Verify with a same-window fixture that updates the button immediately and
the body after 800 ms. Watch only the body. Check an unchanged body and a
window switch separately. Check that a device without the feature refuses
the request before dispatch.

## Build

Build on Windows with Go 1.25+ and Android NDK 28 (adjust NDK path and API
level to the host environment). Android **must** use a system libc-backed DNS
resolver, so do not use `CGO_ENABLED=0` when cross-compiling the production
CLI. Go's pure-Go resolver reads `/etc/resolv.conf`, which Android normally
does not provide.

PowerShell:

```powershell
$env:ANDROID_HOME = "D:\Environment\Android\sdk"
python android/build.py
$ndk = "D:\Environment\Android\sdk\ndk\28.2.13676358\toolchains\llvm\prebuilt\windows-x86_64\bin"
$env:GOOS = "android"
$env:GOARCH = "arm64"
$env:CGO_ENABLED = "1"
$env:CC = Join-Path $ndk "aarch64-linux-android24-clang.cmd"
go build -trimpath -o reinor-agent-android-arm64 ./cmd/agent
```

Generate internal/ui/bridge.jar using JDK 17+, Python 3, Android platform 36
and build-tools 36.0.0 before compiling the Android target. The generated JAR
is ignored by Git. For Termux builds copy the generated JAR from a trusted build
of the same revision, then build with Termux Go and clang.

## Running on Android

Replace the example origin with your own gateway and use a device alias.

Download reinor-android-arm64 and SHA256SUMS from the same trusted GitHub
release. In Termux, from their download directory, run

```sh
grep '  reinor-android-arm64$' SHA256SUMS | sha256sum -c - || exit 1
mkdir -p "$HOME/.local/bin"
install -m 700 reinor-android-arm64 "$HOME/.local/bin/reinor-agent"
"$HOME/.local/bin/reinor-agent" join -gateway https://gateway.example.org -device YOUR_DEVICE
```

Android executes commands with `/system/bin/sh -c` under the Agent identity. The Termux environment and PATH are inherited from the
Termux session. Root access through KernelSU is deliberately not requested
or implied by joining. Do not run the Agent as root unless a separate owner
decision expressly authorizes it. A persistent session grants command
execution under the Agent user, so keep the enrollment file private and avoid
sharing the executable with credentials embedded (it embeds none).

### Managed boot profile

For an owner-managed phone, see the [boot module](../deploy/android-apatch/reinor-boot/README.md).
Version 0.3 adds the external app-data group to the shell identity on every
managed launch. It applies to commands and file transfers, including writes.
Ordinary Termux sessions keep their own app identity. Diagnose a denied
path with `id` and the ownership and mode of each parent directory. Use
`file.inspect` on a regular file inside the directory. The group alone
does not guarantee access on every Android build.

## Known limits

- Termux/Android may stop long-running background work because of battery,
  phantom-process, or vendor-specific lifecycle restrictions. Continuous
  operation, Termux:Boot, and foreground service behavior are not guaranteed
  until tested on the target handset.
- Android and Linux users may have different shell commands and file paths;
  the Gateway does not silently translate Linux commands to Android.
- A pure Go `CGO_ENABLED=0` Android build can start but generally cannot
  resolve DNS without explicit system integration; don't silently hardcode
  a public DNS server or disable TLS certificate validation.
- If a PC ADB session reports a different model than the intended handset,
  do not enroll it using the intended handset's ID.

## Minimum acceptance tests

1. Verify device model and Android API level before deploying to it.
2. Launch the Agent **without root** and confirm WSS enrollment.
3. Approve the request through `list_join_requests` and `approve_join_request`.
4. Verify `list_devices` reports `os=android`, then execute only `id`,
   `uname -a`, `pwd`, and a basic DNS/HTTPS diagnostic.
5. Disconnect/reconnect Wi-Fi and cellular connectivity and verify automatic
   reconnection and preserved credentials.
6. Check that the Agent stops when the user terminates its process and that
   UI is unavailable for temporary sessions and non-shell users.

Do not configure automatic startup until these checks pass on the actual
phone.
