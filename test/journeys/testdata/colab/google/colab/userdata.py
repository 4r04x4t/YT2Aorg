"""The Secrets of Colab."""

from google.colab import user


class SecretNotFoundError(Exception):
    def __init__(self, key):
        super().__init__(f'Secret {key} does not exist.')


class NotebookAccessError(Exception):
    def __init__(self, key):
        super().__init__(f'Notebook does not have access to secret {key}')


class TimeoutException(Exception):
    def __init__(self, key):
        super().__init__(f'Requesting secret {key} timed out. Secrets can only be fetched when running from the Colab UI.')


def get(key):
    secret = user()['secrets'].get(key)
    if secret is None:
        raise SecretNotFoundError(key)
    if secret == 'no answer':
        raise TimeoutException(key)
    if not secret.get('access'):
        raise NotebookAccessError(key)
    return secret['value']
