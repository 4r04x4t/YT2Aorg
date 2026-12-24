"""Test extractor for extras_integration_test.go.

It describes a video on a loopback server and returns its comments and its chat
replay the way YouTube's extractor does: comments page by page from a
__post_extractor, and the replay as a "live_chat" subtitle. Everything after
that is the real yt-dlp, and an update that changes it breaks the tests.
"""

import itertools
from urllib.parse import urlsplit

from yt_dlp.downloader.youtube_live_chat import YoutubeLiveChatFD
from yt_dlp.extractor.common import InfoExtractor

_download_fragment = YoutubeLiveChatFD._download_fragment


def _loopback_fragment(self, ctx, url, info, headers=None, data=None):
    site = urlsplit(info['url'])
    if site.hostname != '127.0.0.1':
        raise AssertionError('the test chat must be on the loopback interface')
    url = url.replace('https://www.youtube.com', f'http://{site.netloc}')
    return _download_fragment(self, ctx, url, info, headers, data)


# --load-info-json fetches the chat without running the extractor, so the
# replacement must be in place as soon as the plugin is loaded.
YoutubeLiveChatFD._download_fragment = _loopback_fragment


class FakeExtrasIE(InfoExtractor):
    IE_NAME = 'fakeextras'
    # /latest leads to whatever video is the newest at that moment.
    _VALID_URL = r'(?P<base>http://127\.0\.0\.1:\d+)/(?:watch/(?P<id>[\w-]+)|latest)$'

    def _pages(self, base, video_id):
        order = self._configuration_arg('comment_sort', ['?'], ie_key='youtube')[0]
        for page in itertools.count():
            data = self._download_json(f'{base}/comments/{page}', video_id, note=f'Comments {page}', query={'sort': order})
            if data.get('disabled'):
                raise self.CommentsDisabled
            yield from data['comments']
            if not data['more']:
                return

    def _get_comments(self, base, video_id):
        limit = int(self._configuration_arg('max_comments', ['1000000'], ie_key='youtube')[0])
        return itertools.islice(self._pages(base, video_id), limit)

    def _real_extract(self, url):
        base, video_id = self._match_valid_url(url).group('base', 'id')
        video_id = video_id or self._download_json(f'{base}/newest', 'latest')['id']
        state = self._download_json(f'{base}/state', video_id)
        info = {
            'id': video_id, 'title': 'Fake', 'availability': 'public', 'live_status': 'was_live',
            'comment_count': state.get('total'), 'duration': 90,
            'formats': [{'format_id': 'v', 'url': f'{base}/media.mp4', 'ext': 'mp4'}],
            '__post_extractor': self.extract_comments(base, video_id),
        }
        if state.get('chat'):
            info['subtitles'] = {'live_chat': [{
                'url': f'{base}/chatpage', 'video_id': video_id, 'ext': 'json', 'protocol': 'youtube_live_chat_replay'}]}
        return info
