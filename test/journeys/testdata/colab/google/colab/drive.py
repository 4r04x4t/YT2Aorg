"""Google Drive as a directory."""

import os

from google.colab import user


def mount(mountpoint, force_remount=False, timeout_ms=120000, readonly=False):
    drive = user()['drive']
    if not drive:
        raise ValueError('mount failed')
    if os.path.lexists(os.path.join(mountpoint, 'MyDrive')):
        print(f'Drive already mounted at {mountpoint}; to attempt to forcibly remount, call drive.mount("{mountpoint}", force_remount=True).')
        return
    os.makedirs(mountpoint, exist_ok=True)
    os.symlink(drive, os.path.join(mountpoint, 'MyDrive'))
    print(f'Mounted at {mountpoint}')
