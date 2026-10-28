# Pi Engine Directory

This directory holds the official standalone macOS Pi executable (`resources/pi-engine/pi`). The app must not substitute a PATH/npm wrapper or require the user to install Node or Pi.

`scripts/build-app.sh` requires a Mach-O executable here and copies it into `BotsTeam.app/Contents/Resources/pi-engine/pi`. It explicitly ad-hoc signs and verifies the **bundled copy**, then checks that Pi starts before signing the outer app. The tracked source executable is not modified. A valid outer app resource seal alone does not prove an extensionless executable under Resources has a valid Mach-O signature.

Local ad-hoc signing changes the bundled copy's signature bytes; its whole-file hash is therefore not expected to equal the source file's hash. This is not notarization or proof of macOS TCC permissions. The CI workflow uses the tracked standalone engine and performs the same bundle checks.
