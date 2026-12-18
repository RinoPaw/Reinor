# Android ARM64 CLI Agent (Termux-first)

The existing Reinor Gateway accepts Android agent identities and uses the same
outbound WSS and owner-approved `join` protocol as Windows/Linux. The single binary embeds an optional UI bridge. Ordinary shell, file and task
operations work without the bridge.

## Foreground UI

On an owner-controlled phone with a pre-authorized shell provider supporting
`/system/bin/su 2000 -c`, start a permanent Agent from Termux as follows.
Select this mode locally only when screen and input access is intended.

```sh
export REINOR_ANDROID_UI=su-shell
~/.local/bin/reinor-agent ui-doctor
~/.local/bin/reinor-agent run -device YOUR_DEVICE
```

For an Agent already running as Android shell UID 2000, select `shell`.
Omit the variable on restart to disable the bridge. The doctor verifies
UiAutomation initialization and prints the bridge UID and SDK. The advertised
`ui.v1` capability reflects local configuration. A revoked grant, unsupported
ROM, locked screen or another automation client can still prevent an operation.
Temporary support sessions cannot use the UI tools. Like any shell-capable
client, a controller with command execution retains the rights of the OS
account. Only grant access to trusted controllers.

Use `invoke` with the current revision from `discover`. Start with
`ui.observe` and a device ID. Optional `screenshot=true` returns a JPEG alongside
up to 450 nodes. `screen.capture` also works on an available Windows desktop.
Coordinates use physical pixels. Scale the displayed JPEG back to
physical_width and physical_height before targeting a point. Use the returned
package and window_id for changes. A unique text or resource_id can target a
clickable node with `ui.tap` or an editable field with `ui.input`. For gestures
use `ui.swipe`. `ui.key` accepts BACK, HOME and ENTER. Include wait_text or
wait_id on a change to wait locally, or call `ui.wait` separately. A response
with action_accepted and WAIT_TIMEOUT requires observation before any retry.
Window IDs can survive in-place content changes. Inspect state before sensitive
actions. Password nodes omit values and reject selector-based input. Screenshots
and ordinary nodes may still contain private data. Request only what is needed.

The bridge runs on demand over private pipes, checks UID 2000 and exits after
one minute idle or on disconnect. It uses Android framework internals that can
vary across releases. No APK or boot service is installed by this feature.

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

## Running on the intended phone

Download reinor-android-arm64 and SHA256SUMS from the same trusted GitHub
release. In Termux, from their download directory, run

```sh
grep '  reinor-android-arm64$' SHA256SUMS | sha256sum -c - || exit 1
mkdir -p "$HOME/.local/bin"
install -m 700 reinor-android-arm64 "$HOME/.local/bin/reinor-agent"
"$HOME/.local/bin/reinor-agent" join -device YOUR_DEVICE
```

Android executes commands with `/system/bin/sh -c`, in the **Termux user
process context**. The Termux environment and PATH are inherited from the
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
   UI calls are unavailable after restarting with the bridge disabled.

Do not configure automatic startup until these checks pass on the actual
phone.
