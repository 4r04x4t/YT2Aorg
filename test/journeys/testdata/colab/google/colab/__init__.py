"""Stands in for the google.colab package of Google's machines in the journey tests.

It has the functions that the notebook uses, with the names, results and exceptions of
https://github.com/googlecolab/colabtools. What the user's browser would answer comes from the file
that COLAB_USER names.
"""

import json
import os


def user():
    """Returns what the user has set up: secrets, files to choose and the Google Drive."""
    with open(os.environ['COLAB_USER'], encoding='utf-8') as file:
        return json.load(file)
