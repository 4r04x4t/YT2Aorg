"""The file chooser."""

import os

from google.colab import user


def _get_unique_filename(filename):
    path, ext = os.path.splitext(filename)
    counter = 0
    while os.path.lexists(filename):
        counter += 1
        filename = f'{path} ({counter}){ext}'
    return filename


def upload(target_dir=''):
    chosen = {name: content.encode() for name, content in user()['files'].items()}
    for name, path in user()['paths'].items():
        if not path:
            raise RuntimeError('MessageError: TypeError: Cannot read properties of undefined')
        with open(path, 'rb') as file:
            chosen[name] = file.read()
    saved = {}
    for name, data in chosen.items():
        local = _get_unique_filename(name)
        with open(local, 'ab') as file:
            file.write(data)
        print(f'Saving {name} to {local}')
        saved[local] = data
    return saved
