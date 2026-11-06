# Pi Engine Directory

## macOS (existing tracked engine)

This directory holds the official standalone macOS Pi executable (`resources/pi-engine/pi`). The app must not substitute a PATH/npm wrapper or require the user to install Node or Pi.

`scripts/build-app.sh` requires a Mach-O executable here and copies it into `BotsTeam.app/Contents/Resources/pi-engine/pi`. It explicitly ad-hoc signs and verifies the **bundled copy**, then checks that Pi starts before signing the outer app. The tracked source executable is not modified. A valid outer app resource seal alone does not prove an extensionless executable under Resources has a valid Mach-O signature.

Local ad-hoc signing changes the bundled copy's signature bytes; its whole-file hash is therefore not expected to equal the source file's hash. This is not notarization or proof of macOS TCC permissions. The CI workflow uses the tracked standalone engine and performs the same bundle checks.

## Windows x64 (separate, verified full release)

`windows.json` pins the official Pi **v1.4.0 full Windows archive**, its byte count/SHA-256, source commit, checksum-list provenance and required companion assets. ARM64 metadata is recorded for audit only; native BotsTeam ARM64 packaging is not enabled.

On native Windows x64, `scripts/build-windows.ps1` calls `scripts/fetch-pi-windows.cjs download`, which downloads only `https://github.com/earendil-works/pi/releases/download/v1.4.0/pi-windows-x64.zip` into a unique scratch/OS-temp directory. It rejects mismatched size or SHA-256 before PowerShell `Expand-Archive` extracts the **whole archive**. It validates Pi/native helper PE x64 headers, version, WASM, themes, assets, export templates, docs and examples, then records a complete file hash inventory in `botsteam-provenance.json`.

The verified directory is moved to `build/pi-engine-windows-x64` and packaged as `build/electron/BotsTeam-win32-x64/resources/pi-engine`. The packager revalidates the inventory before and after copying. **Do not copy only `pi.exe`; do not replace `resources/pi-engine/pi`, extract Windows files here, use a PATH/npm Pi shim, or mix architectures.** The macOS tracked engine and signing flow remain unchanged.

The portable ZIP includes provenance and companion assets, as well as the existing LGPL source/module and models.dev notices. It is not an installer, signed release or a claim of Windows runtime validation. See [Windows support/build boundaries](../../docs/design/windows-support.md) for prerequisites, commands and the native test gate.
