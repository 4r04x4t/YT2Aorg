"""The file chooser."""

from google.colab import user


def upload(target_dir=''):
    chosen = {}
    for name, content in user()['files'].items():
        data = content.encode()
        with open(name, 'ab') as file:
            file.write(data)
        print(f'Saving {name} to {name}')
        chosen[name] = data
    return chosen
