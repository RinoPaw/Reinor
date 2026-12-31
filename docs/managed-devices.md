# Device management and release operations

Upgrade the Gateway and Agents together and rediscover MCP revisions. In particular, refresh `device.list`, `device.inspect`, `enrollment.list`, `screen.capture`, `ui.observe` and `ui.batch`. An old client must observe again after a stale state or an ambiguous action. No upgrade starts simply because the Gateway is running.

## Inventory

Use `device.list` for the inventory and `device.inspect` for one stable `device_id`. `device.rename` takes `device_id` and `display_name`. Names are case-insensitively unique against other names and IDs, with at most 64 printable characters and no outer whitespace. A later real ID takes precedence over an alias, with an audit event. The original ID remains the only routing and enrollment key. Arbitrary device names and command output are never sent to an external notification service.

The Gateway stores permanent inventory in a private file beside the join database with the suffix `.devices`. Approved devices that have never connected have a null last-seen value. The first run reconstructs enrollment identity from the existing join records. Prior connection times cannot be reconstructed. Last seen is checkpointed every 30 seconds and on disconnect. The active join queue excludes decisions, superseded records, and expired requests. Permanent requests expire in seven days. Temporary requests keep their shorter lifetime. Existing approved tickets remain valid.

The owner-protected primary listener serves `GET /devices` (HTML) and `GET /devices.json`. Use the same bearer authentication as MCP. Leave these routes private when configuring a reverse proxy. `device.events` and Gateway logs report disconnects and the third failure in a consecutive sequence. The event list retains the last 512 entries. Success is the fraction of dispatched synchronous and background commands with a known zero exit status over the last 1440 minute buckets. Uncertain outcomes count as failures, and no activity yields null. File and UI operations are excluded.

## Signed releases

First install the supervisor locally under the same OS account as each managed process. Use a dedicated private directory per role, writable only by that account. Put the working executable at `base` (`base.exe` on Windows). Preserve the original working directory, arguments, enrollment paths, and service environment. Do not copy credentials to the release server. Use a service manager with process-group cleanup and restart on failure. A foreground supervisor also works for an interactive Windows user. The supervisor does not register startup jobs or require SSH. It must outlive the child. Closing its console or losing power requires a restart by the OS or operator.

Supply `policy.json` in that directory. Example for the Gateway:

```json
{"role":"gateway","source":"https://releases.example.org/private","public_key":"<64 hex characters>","required_devices":["workstation-demo","server-demo"]}
```

For each Agent use `"role":"agent"` and omit `required_devices`. Pin the Ed25519 public key out of band. If the source needs authentication, provision `REINOR_RELEASE_TOKEN` for the supervisor only. The supervisor removes this variable from the child environment. No redirects are followed. Start the supervisor with the absolute directory as its first argument and original child arguments after that.

```sh
go build -o reinor-supervisor ./cmd/supervisor
./reinor-supervisor /srv/reinor/managed-agent join -device server-demo -gateway https://gateway.example.org
```

On the publishing machine, use a protected hex Ed25519 seed and build a unique immutable release ID. Use the same ID for each required role and platform, incrementing the signed sequence every release. A release ID uses ASCII letters, digits, underscores or hyphens. Sign the actual target binary and verify its platform in the build pipeline.

```sh
go run ./cmd/release -seed-file "$PUBLISHER_SEED_PATH" -release r42 -sequence 42 -role agent -os linux -arch amd64 -binary ./dist/reinor-linux-amd64 -out ./published
```

Publish the directory `published/r42` under the configured HTTPS source. The three required files per target end with `.json`, `.sig` and `.bin`. The signature covers the manifest bytes including release, sequence, role, OS, CPU, size and SHA-256. Publishing a normal GitHub release alone does not authorize an installation.

Call `update.rollout` with `{"release":"r42","confirm":true}` after owner approval. Omit confirm to inspect progress. The Gateway plans all required targets, stages all targets, then switches Agents one at a time and itself last. Poll `update.inspect` for a particular target. For an individual rollout use `update.plan`, `update.stage`, `update.apply` and `update.rollback` with the same release. Include `device_id` for an Agent. Omitting it targets the Gateway. Apply and rollback require `confirm:true`. Acceptance into the queue does not imply completion. Check the reported phase.

Each installation has immutable executable slots, an atomic journal, a request file and a local transition log. The previous executable remains available. The new Agent must receive a registration acknowledgement. The Gateway must serve health and see all required devices connected before its 90-second deadline. The supervisor restores the prior slot on failure. Interrupted activation recovers on restart. A failed download requires a fresh release ID. A stopped campaign leaves already verified Agents on their new version. Inspect individual states and roll back those Agents explicitly if needed. The release mechanism updates managed children only, not the supervisor, publisher or their trust policy. Validate recovery with test devices before switching production. On Linux, run `go test -tags integration -count=1 -timeout 180s ./tests -run TestLoopbackRollout` to build and sign a disposable release, disconnect the operator, and check both processes and the device name after reconnection.

## Windows interaction

With Windows UI enabled, an accepted coordinate click or control invocation
briefly marks the point or control center on the foreground window. The marker
passes input through, takes no focus and leaves the OS cursor in place. It
indicates the requested target only. Check the returned state for the outcome.
Set `REINOR_CLICK_MARKER=0` in the Agent environment to disable it. Scroll,
text input, keyboard commands and the separate Playwright browser are unaffected.
The existing Esc and `%LOCALAPPDATA%\Reinor\STOP` checks still apply.

Set `REINOR_WINDOWS_UI=1` in the interactive Agent environment to enable the Windows bridge. Requires desktop access, Windows PowerShell 5.1 and .NET UI Automation. Call `window.list` or `window.wait` with an optional process name in `package`. Select by PID and `window_id`. `window.activate` checks actual focus. `window.capture` uses PrintWindow to return a PNG and rejects failed, minimized or uniform images. It never substitutes a desktop screenshot. Some GPU surfaces cannot be verified. A crop is specified in physical virtual-desktop coordinates with exclusive right/bottom edges. Map an image point x to `origin_x + floor(x * physical_width / width)`, likewise for y. Negative origins are valid.

Use `ui.observe` for fresh state and node references. Call `ui.click`, `ui.input` (ValuePattern) or `ui.key` (HOME, BACK or ENTER). Use `ui.batch` for multiple steps. The bridge reports a bounded foreground tree. A missing control or a provider without a supported action can require a new observation and explicit coordinate action. Use `window.right_click`, `window.double_click` and `window.scroll`, giving PID, window ID, observation state and physical x/y. Scroll delta is signed wheel detents. For a single tap, use wait_region with an absolute physical rectangle. Negative monitor origins are supported. A monitor, window position or DPI change invalidates comparison. An accepted message without a verified transition is unconfirmed. Do not automatically repeat it. Hold Escape or create `%LOCALAPPDATA%\Reinor\STOP` to block further Windows bridge actions. This stop applies to the Windows bridge, not to unrelated command execution. Run `tests/window-fixture.ps1` on an unlocked test desktop. It creates a temporary form, checks a real capture, invokes its button, verifies the new label and rejects the stale request.

## Browser interaction

Use a dedicated Python environment with Playwright and Chromium installed. Set `REINOR_BROWSER_PYTHON` to its absolute Python executable, `REINOR_BROWSER_DIR` to a private absolute download and journal directory and `REINOR_BROWSER_ORIGINS` to comma-separated exact origins (scheme, host and optional port). Optionally set `REINOR_CHROMIUM` to an installed Chromium-based executable and `REINOR_BROWSER_HEADLESS=1` for testing. This is an isolated browser process with a private pipe. No existing browser profile is attached. Use trusted origins only. The filter is not a network sandbox. Downloaded content can be sensitive.

Call `browser.open` with a URL and a unique `request_id`. Use `tabs` and `select` for popups, `observe` and `wait` for state, then `click` or `fill` with the selected tab and exact state. Match by role and text, text alone or CSS. Side effects use a stable request ID of 8–80 alphanumerics, hyphens or underscores. A repeated request returns a durable receipt. Unknown outcomes need inspection. A native link reports an external handoff without launching it. Check `downloads` for on-disk verification, byte count and destination. Active transfer sizes may be unavailable until completion. Use `close` on the selected tab when finished.

Run `python tests/browser_e2e.py` in the Playwright environment. The test starts a loopback page and disposable browser, exercises a modal and a second tab, retries save and download with the same IDs, checks one file and one download request, and removes the fixture. No personal files or third-party accounts are needed.
