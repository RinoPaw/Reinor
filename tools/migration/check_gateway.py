"""Check systemd's inline Gateway variable names without printing values or reading files."""
import argparse
import shlex
import subprocess
import sys

REQUIRED = ("AGENT_TOKEN_FILE", "CONTROL_TOKEN_FILE", "JOIN_DB")
SETTINGS = REQUIRED + ("LISTEN_ADDR",)


def check(inline, has_files):
    """Return a status and diagnostics made only from known setting names."""
    names = set()
    for item in shlex.split(inline):
        name, separator, value = item.partition("=")
        if separator and value:
            names.add(name)
    errors = []
    for suffix in SETTINGS:
        old, new = "RINOMESH_" + suffix, "REINOR_" + suffix
        if old in names:
            if new in names:
                errors.append(f"Resolve both definitions of {old} and {new}")
            else:
                errors.append(f"Rename {old} to {new} and retain its value")
        elif new not in names and suffix in REQUIRED and not has_files:
            errors.append(f"Missing {new}")
    if not has_files and not names.intersection({"REINOR_PUBLIC_ORIGIN", "REINOR_MCP_ORIGIN"}):
        errors.append("Set REINOR_PUBLIC_ORIGIN or REINOR_MCP_ORIGIN")
    if has_files:
        return (1 if errors else 2), errors + [
            "EnvironmentFile is in use. Check file definitions and overrides manually."
        ]
    return (1, errors) if errors else (0, ["Inline names checked. Verify paths and permissions separately."])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("unit", help="Installed Gateway service unit")
    unit = parser.parse_args().unit
    if not unit.endswith(".service") or unit.startswith("-") or "/" in unit:
        parser.error("Expected a systemd service name")

    def prop(name):
        return subprocess.check_output(
            ["systemctl", "show", "--value", "--property=" + name, "--", unit],
            stderr=subprocess.DEVNULL, text=True,
        ).strip()

    try:
        if prop("LoadState") != "loaded":
            raise ValueError
        status, lines = check(prop("Environment"), bool(prop("EnvironmentFiles")))
    except (OSError, subprocess.SubprocessError, ValueError):
        print("Cannot verify the loaded unit. Inspect its configuration locally.", file=sys.stderr)
        return 2
    print(*lines, sep="\n")
    return status


if __name__ == "__main__":
    sys.exit(main())
