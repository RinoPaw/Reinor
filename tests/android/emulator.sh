#!/usr/bin/env bash
# Only for disposable CI runners. Use a new AVD and explicitly target its serial.
set -euo pipefail
export ANDROID_SERIAL=emulator-5586
sdk="$ANDROID_HOME"
platform="$sdk/platforms/android-36/android.jar"
export PATH="$sdk/build-tools/36.0.0:$sdk/platform-tools:$sdk/emulator:$PATH"
out=$(mktemp -d)
image='system-images;android-35;google_apis;x86_64'
sdkmanager 'emulator' 'platform-tools' "$image" >/dev/null
echo no | avdmanager create avd -n reinor-ci -k "$image" --force
sudo setfacl -m "u:$USER:rw" /dev/kvm
emulator -avd reinor-ci -port 5586 -no-window -no-audio -no-snapshot -no-boot-anim -gpu swiftshader_indirect >"$out/emulator.log" 2>&1 &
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
timeout 180 adb wait-for-device
timeout 180 bash -c 'until [[ $(adb shell getprop sys.boot_completed | tr -d "\r") == 1 ]]; do sleep 2; done'
adb shell input keyevent KEYCODE_WAKEUP
adb shell wm dismiss-keyguard
adb install "$out/test.apk"
adb push "$out/ui-test" /data/local/tmp/ui-test
adb shell chmod 700 /data/local/tmp/ui-test
adb shell am start -W -n dev.reinor.fixture/.Fixture
sleep 2
adb shell 'cd /data/local/tmp && REINOR_FIXTURE=1 ./ui-test -test.v -test.run TestAndroidFeedback -test.timeout 40s'
