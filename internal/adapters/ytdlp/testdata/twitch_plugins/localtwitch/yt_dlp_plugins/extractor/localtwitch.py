"""Points yt-dlp's real Twitch extractors at a loopback server.

Only the two addresses change. Everything else, from the questions to the
downloads, is the code that asks the real site, so an update of yt-dlp that
changes it breaks the tests in twitch_integration_test.go.
"""

import json
import os

from yt_dlp.extractor import twitch
from yt_dlp.extractor.common import InfoExtractor

SERVER = os.environ['YT2AORG_LOCAL_TWITCH']
assert SERVER.startswith('http://127.0.0.1:'), 'tests never ask the real site'


def ask_local_server(self, video_id, ops, note, fatal=True):
    return self._download_json(
        f'{SERVER}/gql', video_id, note, data=json.dumps(ops).encode(),
        headers={'Content-Type': 'text/plain;charset=UTF-8', 'Client-ID': self._CLIENT_ID}, fatal=fatal)


twitch.TwitchBaseIE._download_base_gql = ask_local_server
twitch.TwitchBaseIE._USHER_BASE = f'{SERVER}/usher'


class LocalTwitchIE(InfoExtractor):
    """yt-dlp wants every plugin to have an extractor."""

    _VALID_URL = r'localtwitch:(?P<id>.+)'
