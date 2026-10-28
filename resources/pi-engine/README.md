# Pi Engine Directory

This directory holds the bundled standalone Pi executable (`resources/pi-engine/pi`).

- **Local packaging**: Place the standalone `pi` single-file binary here, or ensure `pi` is installed on PATH (e.g. `/opt/homebrew/bin/pi` or via `npm i -g @earendil-works/pi-coding-agent`).
- **CI / GitHub Actions**: The automated workflow installs Pi during the test and build steps, and `scripts/build-app.sh` bundles it automatically into `BotsTeam.app/Contents/Resources/pi-engine/pi`.
