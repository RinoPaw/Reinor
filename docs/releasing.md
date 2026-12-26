# GitHub Releases and branch policy

Reinor uses **main** as the only long-lived development branch. The Windows 7 x86 package builds from the same tag with Go 1.20.14 and `-modfile=go.win7.mod`. Keep the protocol and scheduler shared. CI runs the 32-bit executable against the Gateway on a current Windows runner. Native Windows 7 remains a separate manual test. The legacy toolchain no longer receives security fixes.

## Single-owner upgrade policy

Reinor is a personal tool with no backward compatibility commitment. Follow the
[development rules](../AGENTS.md). Replace superseded protocols, configuration keys
and tool names in the same change. Ship affected components together. Document
the required upgrade, one-time data migration if needed, and verification steps.
Keep current platform targets, including Windows 7 x86, on the same protocol.

## Release contract

- Source of truth: GitHub repository `RinoPaw/Reinor`, branch `main`.
- CI: every push and pull request runs Go tests, vet, and cross-compilation.
- Releases: a maintainer **explicitly pushes a version tag** `vMAJOR.MINOR.PATCH` pointing to a commit already in `main`. The release workflow refuses a tag whose commit is not contained in `main`.
- GitHub Actions builds Windows x64 and Win7 x86, Linux, macOS and Android Agents, the Linux Gateway and `SHA256SUMS`.
- The release uploads these binaries and a checksum manifest to the public GitHub Releases page. No files are copied from a developer workstation. No production Gateway, Agent, client, registry, token or credential is updated by publishing a release.
- Downloads should use **versioned** release assets, never build artifacts from an arbitrary local machine. The checksum file detects corruption but cannot substitute for publisher identity or a signature; code signing / provenance attestation are future improvements.

## One-time Windows support

The recipient downloads `reinor-windows-amd64.exe` from the selected GitHub Release and follows [temporary support](temporary-support.md). When packaging the optional launcher, place the verified binary beside `Start-Temporary-Support.cmd` as `reinor-agent.exe`. Recipients supply the trusted gateway, verify what remote command access means, and give the operator the `join_...` Request ID. The randomly generated `temp-support-...` device ID avoids reusing another recipient's active session. The operator approves the corresponding request and revokes it afterward. Running it does not require local administrator privileges.

Permanent enrollment continues to use `reinor-agent.exe join -gateway https://gateway.example.org -device DEVICE_ID` and writes a persistent credential with the user's explicit authorization. Temporary enrollment uses `-temporary` and stores no credential.

## Version creation

After validating the exact main revision and CI results:

```sh
git checkout main
git pull --ff-only origin main
git tag -a v0.1.0 -m "Reinor v0.1.0"
git push origin v0.1.0
```

The tag in this example is illustrative; **do not run it blindly**. Each release version should be chosen after review. Check `https://github.com/RinoPaw/Reinor/releases` and confirm assets/checksums once CI completes.

## Branch retirement

Before deleting an old branch, compare its tip with main and either merge valuable unique commits, preserve an intentionally separate compatibility snapshot under a Git tag, or explicitly record why its work is obsolete. Deleting a ref does not uninstall any previously deployed Agent or Gateway. Never delete the branch currently selected as GitHub's default.
