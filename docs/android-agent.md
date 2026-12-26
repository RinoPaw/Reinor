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
The gateway routes through `ui.v2`. Inspect `ui.observe` for the accessibility
tree, `ui.capture` for screenshots, `ui.input` for node actions (text and
selector taps), and `ui.inject` for coordinate gestures and key events.
These are estimates. Manufacturer policies, protected windows and other
automation clients can still prevent operations. Unknown grants are reported
as PERMISSION_UNKNOWN. A real permission failure updates the relevant field
on the next capability refresh. A successful operation clears the failure.

Use `reinor-agent ui-doctor` with no active bridge to check the Android
connection without interacting with the screen. The bridge starts on demand
and exits on disconnect or after one minute idle.

## Foreground interaction

Upgrade Gateway and Android Agent together and rediscover the tools. This
release removes the separate tap, input, swipe, key and wait endpoints.
The following objects are the arguments to the discovered operation.

1. Invoke `ui.observe` with `{"device_id":"phone"}`. It returns the foreground
   package, window_id, a state fingerprint and up to 450 visible nodes. For
   a JPEG add `screenshot:true`. Use physical pixels for gestures. Scale JPEG
   coordinates by physical_width/width and physical_height/height.
2. To follow changes without repeated trees, send the last state as `since`.
   Optional `wait_ms` waits on the device for up to 10 seconds. Unchanged
   replies omit nodes. Explicit screenshots are always fresh. Specify
   `wait_text` or `wait_id` to wait for a particular node. Combining a selector
   and `since` requires both the target and a change.
3. Invoke `ui.act` with the observed package, window_id and state. For example,
   given a two-page test form within the same window, substitute its exact state.

```json
{
  "device_id": "phone",
  "package": "dev.example.form",
  "window_id": 7,
  "state": "<state from ui.observe>",
  "steps": [
    {"op":"tap","text":"Next","wait_text":"Preview"},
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

### Visual feedback for a single tap

Upgrade the Android Agent and Gateway together, then refresh discovery.
The Gateway requires the Agent to advertise `ui.visual.v1` before dispatch.
Ordinary plans still use tree feedback only. For an image-only page, add
these fields to a fresh `ui.act` request with device, package, window and state:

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
