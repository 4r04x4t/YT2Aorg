"""Test extractor for live_integration_test.go.

It describes a live stream on a loopback server the way YouTube's extractor
does and hands the formats to yt-dlp's own YoutubeIE code. Everything after
the metadata (fragment generator, downloader, resume files, chat) is therefore
the real yt-dlp, and an update that changes it breaks the tests.
"""

from yt_dlp.extractor.common import InfoExtractor

FORMATS = {
    'V': {'ext': 'mp4', 'vcodec': 'avc1.42c00d', 'acodec': 'none', 'width': 160, 'height': 90, 'container': 'mp4_dash'},
    'A': {'ext': 'm4a', 'vcodec': 'none', 'acodec': 'mp4a.40.2', 'container': 'm4a_dash'},
    'B': {'ext': 'm4a', 'vcodec': 'none', 'acodec': 'mp4a.40.2', 'container': 'm4a_dash'},
}


class FakeLiveIE(InfoExtractor):
    IE_NAME = 'fakelive'
    _VALID_URL = r'(?P<base>http://127\.0\.0\.1:\d+)/(?P<id>watch)$'

    def _state(self, base, video_id):
        return self._download_json(f'{base}/state', video_id, note='Reading the stream state')

    def _dash(self, base, state):
        return [{
            **FORMATS[name], 'format_id': name, '_itag': name, '_client': 'web', 'url': f'{base}/media/{name}',
            'is_from_start': True, 'target_duration': state['fragment'],
        } for name in state['formats']]

    def _from_start(self, base, url, video_id, state):
        youtube = self._downloader.get_info_extractor('Youtube')
        formats = self._dash(base, state)
        youtube._initial_extract = lambda *args, **kwargs: (
            None, None, None, None, [self._state(base, video_id)], None)
        youtube._list_formats = lambda video, micro, details, responses, players: (
            None, responses[0]['status'], self._dash(base, responses[0]), None)
        youtube._prepare_live_from_start_formats(
            formats, video_id, state['began'], url, url, {}, state['status'] == 'is_live')
        return formats

    def _chat(self, base, video_id):
        from yt_dlp.downloader import youtube_live_chat

        original = youtube_live_chat.YoutubeLiveChatFD._download_fragment

        def loopback(self, ctx, url, info, headers=None, data=None):
            return original(self, ctx, url.replace('https://www.youtube.com', base), info, headers, data)

        youtube_live_chat.YoutubeLiveChatFD._download_fragment = loopback
        return {'live_chat': [{
            'url': f'{base}/chatpage', 'video_id': video_id, 'ext': 'json', 'protocol': 'youtube_live_chat'}]}

    def _real_extract(self, url):
        base, video_id = self._match_valid_url(url).group('base', 'id')
        state = self._state(base, video_id)
        info = {
            'id': video_id, 'title': 'fake', 'availability': 'public',
            'live_status': state['status'], 'release_timestamp': int(state['began']),
        }
        if state['rendition']:
            info['formats'] = [{
                'format_id': 'hls-90', 'url': f'{base}/hls/v.m3u8', 'ext': 'mp4', 'protocol': 'm3u8_native',
                'vcodec': 'avc1', 'acodec': 'none', 'height': 90,
            }, {
                'format_id': state['rendition'], 'url': f'{base}/hls/a.m3u8', 'ext': 'mp4', 'protocol': 'm3u8_native',
                'vcodec': 'none', 'acodec': 'mp4a'}]
        elif state['hls']:
            info['formats'] = [{
                'format_id': 'hls', 'url': f'{base}/hls/live.m3u8', 'ext': 'mp4', 'protocol': 'm3u8_native',
                'vcodec': 'avc1', 'acodec': 'mp4a'}]
        else:
            info['formats'] = self._from_start(base, url, video_id, state)
        if state['chat']:
            info['subtitles'] = self._chat(base, video_id)
        return info
