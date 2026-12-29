"""Build the device bridge for go:embed. Requires JDK 17+ and Android SDK 36."""
from pathlib import Path
import os, subprocess, tempfile, zipfile

base = Path(__file__).resolve().parent
sdk = Path(os.environ.get("ANDROID_HOME") or os.environ["ANDROID_SDK_ROOT"])
platform = sdk / "platforms/android-36/android.jar"
d8 = sdk / "build-tools/36.0.0/lib/d8.jar"
target = base.parent / "internal/ui/bridge.jar"

with tempfile.TemporaryDirectory() as tmp:
    out = Path(tmp)
    subprocess.run(["javac", "-encoding", "UTF-8", "-source", "8", "-target", "8",
                    "-bootclasspath", platform, "-d", out, base / "Bridge.java"], check=True)
    subprocess.run(["java", "-cp", d8, "com.android.tools.r8.D8", "--lib", platform,
                    "--min-api", "26", "--output", out, *sorted(out.rglob("*.class"))], check=True)
    target.parent.mkdir(exist_ok=True, parents=True)
    with zipfile.ZipFile(target, "w") as jar:
        # Align the uncompressed dex data to a 4-byte boundary.
        info = zipfile.ZipInfo("classes.dex")
        info.extra = bytes.fromhex("feca0300000000")
        jar.writestr(info, (out / "classes.dex").read_bytes())
