"""Stands in for YouTube's web player in the journey tests.

The classes replace yt-dlp's own YouTube extractors, but only the part that
reads a page. The names, links, format selection, downloads, merging and side
files are those of the real yt-dlp, so its output looks like that of a real
YouTube video. For live streams the code of the real extractor also makes the
fragments, from data that this file supplies.
"""

import urllib.parse

from yt_dlp.extractor.youtube import YoutubeIE, YoutubeTabIE
from yt_dlp.utils import ExtractorError

SITE = 'https://www.youtube.com/journeys'
MEDIA = 'https://rr1---sn-journeys.googlevideo.com/live'
# YouTube tells the bitrate. Without it, a recording claims room for 4 GB.
LIVE_FORMATS = {
    'V': {'ext': 'mp4', 'vcodec': 'avc1.42c00d', 'acodec': 'none', 'width': 160, 'height': 90, 'tbr': 250, 'container': 'mp4_dash'},
    'A': {'ext': 'm4a', 'vcodec': 'none', 'acodec': 'mp4a.40.2', 'tbr': 64, 'container': 'm4a_dash'},
}


class JourneyVideoIE(YoutubeIE, plugin_name='journeys'):
    def _page(self, video_id):
        page = self._download_json(f'{SITE}/video/{video_id}', video_id, note='Downloading player')
        if page.get('problem'):
            raise ExtractorError(page['problem'], expected=True)
        return page

    def _real_extract(self, url):
        video_id = self._match_id(url)
        page = self._page(video_id)
        # A plugin may not change the name of the extractor: it is part of the
        # item's identifier on archive.org.
        info = {**page['info'], 'extractor': 'youtube', 'extractor_key': 'Youtube'}
        if page.get('live', {}).get('status') == 'is_live':
            info['formats'] = [*self._from_start(url, video_id, page['live']), {
                'format_id': '300', 'url': f'{MEDIA}/{video_id}/hls/live.m3u8', 'ext': 'mp4',
                'protocol': 'm3u8_native', 'vcodec': 'avc1.42c00d', 'acodec': 'mp4a.40.2', 'width': 160, 'height': 90,
                'tbr': 314}]
        return info

    def _dash(self, video_id, live):
        return [{
            **values, 'format_id': name, '_itag': name, '_client': 'web', 'url': f'{MEDIA}/{video_id}/dash/{name}',
            'is_from_start': True, 'target_duration': live['fragment'],
        } for name, values in LIVE_FORMATS.items()]

    def _from_start(self, url, video_id, live):
        formats = self._dash(video_id, live)
        self._initial_extract = lambda *args, **kwargs: (
            None, None, None, None, [self._page(video_id)['live']], None)
        self._list_formats = lambda video, micro, details, responses, players: (
            None, responses[0]['status'], self._dash(video_id, responses[0]), None)
        self._prepare_live_from_start_formats(
            formats, video_id, live['began'], url, url, {}, live['status'] == 'is_live')
        return formats


class JourneyTabIE(YoutubeTabIE, plugin_name='journeys'):
    def _real_extract(self, url):
        parts = [part for part in urllib.parse.urlparse(url).path.split('/') if part]
        if parts[0] in ('channel', 'c', 'user'):
            parts = parts[1:]
        name, tab = parts[0], parts[1] if len(parts) > 1 else ''
        query = urllib.parse.urlencode({'channel': name, 'tab': tab})
        page = self._download_json(f'{SITE}/tab?{query}', name, note='Downloading tab')
        if page.get('problem'):
            raise ExtractorError(page['problem'], expected=True)
        entries = [{
            **self.url_result(entry['url'], YoutubeIE, entry['id'], entry['title']),
            'channel_id': page['id'], 'channel': page['title'],
        } for entry in page['entries']]
        return self.playlist_result(
            entries, page['id'], f'{page["title"]} - {(tab or "videos").title()}',
            channel=page['title'], channel_id=page['id'], uploader_id=page['handle'],
            channel_url=f'https://www.youtube.com/channel/{page["id"]}')
