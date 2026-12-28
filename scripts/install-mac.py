#!/usr/bin/env python3
"""Upgrade a signed local BotsTeam installation without changing Dock preferences."""
import argparse
import ctypes
import fcntl
import hashlib
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
APP = Path('/Applications/BotsTeam.app')
BUILD = ROOT / APP.name
HISTORY = Path.home() / 'Library/Application Support/BotsTeam-previous'
BACKEND = 'Contents/Resources/BotsTeam-backend'
MAIN = 'Contents/MacOS/BotsTeam'


def run(*cmd):
    return subprocess.check_output(cmd, text=True).strip()


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def digest(path):
    sha = hashlib.sha256()
    with path.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            sha.update(chunk)
    return sha.hexdigest()


def signature(app):
    check(app.is_dir() and not app.is_symlink(), f'Not a physical app: {app}')
    info = plistlib.loads((app / 'Contents/Info.plist').read_bytes())
    check(info['CFBundleIdentifier'] == 'com.chi.botsteam' and info['CFBundleExecutable'] == 'BotsTeam', 'Unexpected app identity')
    run('/usr/bin/codesign', '--verify', '--deep', '--strict', app)
    return run('/usr/bin/codesign', '-dr', '-', app)


def manifest(app):
    return {str(p.relative_to(app)): (p.lstat().st_mode, os.readlink(p) if p.is_symlink() else
            digest(p) if p.is_file() else None) for p in app.rglob('*')}


def processes():
    for line in run('/bin/ps', '-axo', 'pid=,ppid=,comm=').splitlines():
        parts = line.strip().split(None, 2)
        if len(parts) == 3 and parts[2].endswith(('/' + MAIN, '/' + BACKEND)):
            yield tuple(parts)


def archive(old, destination):
    signature(old)
    before = manifest(old)
    inode = old.stat().st_ino
    with tempfile.TemporaryDirectory(dir=destination.parent) as tmp:
        work = Path(tmp)
        saved = destination
        if not saved.exists():
            saved = work / 'archive.zip'
            run('/usr/bin/ditto', '-c', '-k', '--sequesterRsrc', '--keepParent', old, saved)
        check(not saved.is_symlink(), 'Refusing linked archive')
        restored = work / 'restore' / old.name
        run('/usr/bin/ditto', '-x', '-k', saved, restored.parent)
        signature(restored)
        check(manifest(restored) == before, f'Archive mismatch: {old}')
        if saved != destination:
            os.link(saved, destination)
        check(not old.is_symlink() and old.stat().st_ino == inode and manifest(old) == before, 'Source changed during archive')
        check(not any(path.startswith(str(old) + '/') for _, _, path in processes()), 'Backup is running')
        shutil.rmtree(old)
        print('Verified archive:', destination)


def legacy():
    for base, pattern in [(APP.parent, r'BotsTeam\.app\.bak\.\d{8}-\d{6}'),
                          (HISTORY, r'BotsTeam-\d{8}-\d{6}\.app')]:
        check(not base.is_symlink(), f'Unexpected link: {base}')
        for old in sorted(base.iterdir()):
            if re.fullmatch(pattern, old.name):
                archive(old, HISTORY / (old.name + '.zip'))


def inspect(mode):
    return run('/usr/bin/swift', ROOT / 'scripts/check-mac-install.swift', mode)


def verify_running():
    output = inspect('running')
    pid = output.splitlines()[0]
    rows = list(processes())
    check(len(rows) == 2, 'Expected exactly one desktop and one backend')
    for relative in [MAIN, BACKEND]:
        binary = APP / relative
        matches = [p for p, parent, path in rows if path == str(binary) and (p if relative == MAIN else parent) == pid]
        check(len(matches) == 1, f'Unexpected running path: {binary}')
        mapped = run('/usr/sbin/lsof', '-a', '-p', matches[0], '-d', 'txt', '-Fin')
        check(f'i{binary.stat().st_ino}\nn{binary}\n' in mapped + '\n', f'Running stale binary: {binary}')
    print(output, '\nRunning backend SHA-256:', digest(APP / BACKEND))


def stopped():
    inspect('stopped')
    check(not list(processes()), 'BotsTeam desktop or backend is still running')


def swap(left, right):
    # RENAME_SWAP keeps the target present even if the installer is interrupted.
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.renamex_np(os.fsencode(left), os.fsencode(right), 2):
        raise OSError(ctypes.get_errno(), 'Atomic application exchange failed')


def install():
    stopped()
    identity = signature(APP)
    check('certificate' in identity and identity == signature(BUILD), 'Signing identity changed or ad-hoc build')
    for app in (APP, BUILD):
        check([child.name for child in app.iterdir()] == ['Contents'] and not (app / 'Contents').is_symlink(), 'Unexpected bundle layout')
    original = APP.stat()
    expected = manifest(BUILD)
    legacy()
    with tempfile.TemporaryDirectory(prefix='.botsteam-update-', dir=APP.parent) as tmp:
        staged = Path(tmp) / 'payload.app'
        run('/usr/bin/ditto', BUILD, staged)
        check(signature(staged) == identity and manifest(staged) == expected, 'Staging mismatch')
        stopped()
        check(os.path.samestat(original, APP.stat()) and not APP.is_symlink(), 'Installed bundle changed during staging')
        # Keep the bundle directory itself (including its Dock bookmark identity).
        swap(staged / 'Contents', APP / 'Contents')
        try:
            os.utime(APP, None)
            check(signature(APP) == identity and manifest(APP) == expected, 'Installed bytes mismatch')
        except Exception:
            swap(staged / 'Contents', APP / 'Contents')
            raise
    run('/usr/bin/open', str(APP))
    for _ in range(40):
        if any(path == str(APP / BACKEND) for _, _, path in processes()):
            break
        time.sleep(.5)
    verify_running()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['archive-legacy', 'verify', 'install'])
    args = parser.parse_args()
    check(sys.platform == 'darwin' and os.geteuid() != 0, 'Run as the macOS desktop user')
    HISTORY.mkdir(exist_ok=True, mode=0o700)
    check(not HISTORY.is_symlink(), 'Unexpected history link')
    with (HISTORY / '.install.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.action == 'install':
            install()
        elif args.action == 'archive-legacy':
            legacy()
            print(inspect('paths'))
        else:
            signature(APP)
            check(manifest(APP) == manifest(BUILD), 'Installed bundle differs from local build')
            verify_running()


if __name__ == '__main__':
    try:
        main()
    except (OSError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
