#!/usr/bin/env bash
# Only for disposable CI runners. Use a new AVD and explicitly target its serial.
set -euo pipefail
export ANDROID_SERIAL=emulator-5554
sdk="$ANDROID_HOME"
platform="$sdk/platforms/android-36/android.jar"
export PATH="$sdk/build-tools/36.0.0:$sdk/platform-tools:$sdk/emulator:$PATH"
out=$(mktemp -d)
export ANDROID_AVD_HOME="$out/avd"
mkdir -p "$ANDROID_AVD_HOME"
image='system-images;android-35;google_apis;x86_64'
sdkmanager 'emulator' 'platform-tools' "$image" >/dev/null
echo no | avdmanager create avd -n reinor-ci -k "$image" -p "$ANDROID_AVD_HOME/reinor-ci.avd" --device pixel_6 --force
if [[ ! -e "$ANDROID_AVD_HOME/reinor-ci.ini" ]]; then
  test -f "$ANDROID_AVD_HOME/reinor-ci.avd/config.ini"
  printf 'avd.ini.encoding=UTF-8\npath=%s\ntarget=android-35\n' "$ANDROID_AVD_HOME/reinor-ci.avd" > "$ANDROID_AVD_HOME/reinor-ci.ini"
fi
emulator -list-avds | grep -Fx reinor-ci
adb start-server
sudo setfacl -m "u:$USER:rw" /dev/kvm
emulator -avd reinor-ci -port 5554 -no-window -no-audio -no-snapshot -no-boot-anim -gpu swiftshader >"$out/emulator.log" 2>&1 &
pid=$!
trap 'kill "$pid" 2>/dev/null || true; tail -12 "$out/emulator.log"' EXIT
mkdir "$out/classes"
javac -source 8 -target 8 -bootclasspath "$platform" -d "$out/classes" tests/android/Fixture.java
d8 --lib "$platform" --min-api 26 --output "$out" "$out"/classes/dev/reinor/fixture/*.class
aapt2 link -I "$platform" --manifest tests/android/AndroidManifest.xml -o "$out/test.apk"
(cd "$out" && zip -q test.apk classes.dex)
keytool -genkeypair -keystore "$out/test.jks" -storepass android -keypass android -alias test -keyalg RSA -dname CN=Test -validity 1
apksigner sign --ks "$out/test.jks" --ks-pass pass:android "$out/test.apk"
CGO_ENABLED=1 GOOS=android GOARCH=amd64 CC="$sdk/ndk/28.2.13676358/toolchains/llvm/prebuilt/linux-x86_64/bin/x86_64-linux-android26-clang" go test -c -o "$out/ui-test" ./internal/ui
kill -0 "$pid"
timeout 90 adb wait-for-device
timeout 180 bash -c 'until [[ $(adb shell getprop sys.boot_completed | tr -d "\r") == 1 ]]; do sleep 2; done'
# Only the disposable AVD is affected. Keep the display on across all three
# launches. The fixture's 800 ms content timers still run in real time.
adb shell svc power stayon true
adb shell settings put system screen_off_timeout 600000
adb shell settings put global window_animation_scale 0
adb shell settings put global transition_animation_scale 0
adb shell settings put global animator_duration_scale 0
adb install "$out/test.apk"
adb push "$out/ui-test" /data/local/tmp/ui-test
adb shell chmod 700 /data/local/tmp/ui-test
# Report both fixture results even if one test fails. Never rerun a failed action.
result=0
run_fixture() {
  adb shell am force-stop dev.reinor.fixture
  adb shell input keyevent KEYCODE_WAKEUP
  adb shell wm dismiss-keyguard
  adb shell am start -W -n dev.reinor.fixture/.Fixture --es mode "$1"
  if ! adb shell "cd /data/local/tmp && REINOR_FIXTURE=1 ./ui-test -test.v -test.run ^$2$ -test.timeout 50s"; then
    result=1
    adb shell dumpsys window | grep -E 'mCurrentFocus=|mFocusedApp=|mTopFocusedDisplayId=' || true
    adb shell dumpsys power | grep -E 'mWakefulness=|Display Power:' || true
    adb logcat -d -b crash -t 20 || true
  fi
}
run_fixture native TestAndroidFeedback
run_fixture web TestAndroidWebForm
# Confirm that a new app instance and a new bridge are independent of prior state.
run_fixture native TestAndroidFeedback
exit "$result"
