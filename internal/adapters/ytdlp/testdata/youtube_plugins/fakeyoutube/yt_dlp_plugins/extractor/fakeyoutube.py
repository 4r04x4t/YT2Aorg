"""Answers for requests_integration_test.go.

yt-dlp's own YouTube extractor runs unchanged. Only the network is replaced: every
answer is made up here, and each request is written to the file that
YT2AORG_FAKE_YOUTUBE_LOG names. An update of yt-dlp that asks YouTube for more or in
another way breaks the test.
"""

import io
import json
import os

from yt_dlp.networking import Response
from yt_dlp.YoutubeDL import YoutubeDL

VIDEO = 'aaaaaaaaaaa'
BLOCKED = 'bbbbbbbbbbb'


def _token(token):
    return {'continuationItemRenderer': {'continuationEndpoint': {'continuationCommand': {'token': token}}}}


def _page(*items):
    return {'onResponseReceivedEndpoints': [{'reloadContinuationItemsCommand': {'continuationItems': list(items)}}]}


def _comment(comment_id):
    return {'commentThreadRenderer': {'comment': {'commentRenderer': {
        'commentId': comment_id, 'contentText': {'runs': [{'text': 'text'}]}, 'authorText': {'simpleText': '@a'}}}}}


def _player(client, video_id):
    if video_id == BLOCKED:
        return {'playabilityStatus': {'status': 'LOGIN_REQUIRED', 'reason': 'Sign in to confirm you’re not a bot'},
                'videoDetails': {'videoId': video_id, 'title': 'Blocked'}}
    formats = [
        {'itag': 248, 'mimeType': 'video/webm; codecs="vp9"', 'bitrate': 100, 'width': 10, 'height': 10,
         'contentLength': '1000', 'quality': 'hd1080', 'fps': 25},
        {'itag': 251, 'mimeType': 'audio/webm; codecs="opus"', 'bitrate': 100,
         'contentLength': '1000', 'quality': 'tiny', 'audioQuality': 'AUDIO_QUALITY_MEDIUM'}]
    streaming = {'formats': [], 'adaptiveFormats': formats}
    if client == 'WEB':  # the page itself offers no usable link
        streaming['serverAbrStreamingUrl'] = 'https://media.invalid/'
    else:
        streaming['hlsManifestUrl'] = f'https://manifest.googlevideo.com/{client}.m3u8'
        for fmt in formats:
            fmt['url'] = f'https://rr1.googlevideo.com/videoplayback?itag={fmt["itag"]}'
    return {
        'playabilityStatus': {'status': 'OK'}, 'streamingData': streaming,
        'videoDetails': {'videoId': video_id, 'title': 'Title', 'lengthSeconds': '10', 'channelId': 'UC' + 'a' * 22,
                         'shortDescription': 'Text', 'isLiveContent': False},
        'microformat': {'playerMicroformatRenderer': {'title': {'simpleText': 'Title'}, 'isUnlisted': False}}}


def _watch(video_id):
    config = {'INNERTUBE_API_KEY': 'k', 'INNERTUBE_CONTEXT': {'client': {'clientName': 'WEB', 'clientVersion': '2.0'}},
              'PLAYER_JS_URL': '/s/player/12345678/player_ias.vflset/en_US/base.js'}
    data = {'contents': {'twoColumnWatchNextResults': {'results': {'results': {'contents': [
        {'videoPrimaryInfoRenderer': {'title': {'runs': [{'text': 'Title'}]}}},
        {'itemSectionRenderer': {'sectionIdentifier': 'comment-item-section', 'contents': [_token('header')]}}]}}}}}
    return (f'<script>ytcfg.set({json.dumps(config)});</script>'
            f'<script>var ytInitialPlayerResponse = {json.dumps(_player("WEB", video_id))};</script>'
            f'<script>var ytInitialData = {json.dumps(data)};</script>')


def _next(token):
    if token != 'header':
        return _page(_comment('c1'), _comment('c2'))
    menu = [{'title': name, 'serviceEndpoint': {'continuationCommand': {'token': name}}} for name in ('top', 'new')]
    return _page({'commentsHeaderRenderer': {
        'countText': {'runs': [{'text': '2'}]}, 'sortMenu': {'sortFilterSubMenuRenderer': {'subMenuItems': menu}}}})


def _answer(url, data):
    """Returns the kind of the request and its answer."""
    if '/youtubei/v1/player' in url:
        request = json.loads(data)
        return 'player', 'application/json', json.dumps(_player(request['context']['client']['clientName'], request['videoId']))
    if '/youtubei/v1/next' in url:
        return 'comments', 'application/json', json.dumps(_next(json.loads(data).get('continuation')))
    if '/watch?' in url:
        return 'page', 'text/html', _watch(BLOCKED if BLOCKED in url else VIDEO)
    if '/videoplayback' in url:
        return 'media', 'video/webm', 'x' * 1000
    if '.m3u8' in url:
        return 'manifest', 'application/x-mpegURL', '#EXTM3U\n'
    if 'ytimg.com' in url:
        return 'thumbnail', 'image/webp', 'x'
    if url.endswith('.js'):
        return 'script', 'text/javascript', 'var a = 1;'
    return 'app', 'text/html', '<script>ytcfg.set({"INNERTUBE_API_KEY": "k"});</script>'


def _urlopen(self, request):
    url, data = (request, None) if isinstance(request, str) else (request.url, request.data)
    kind, content_type, body = _answer(url, data)
    with open(os.environ['YT2AORG_FAKE_YOUTUBE_LOG'], 'a', encoding='utf-8') as log:
        log.write(kind + '\n')
    return Response(io.BytesIO(body.encode()), url, {'Content-Type': content_type}, 200)


YoutubeDL.urlopen = _urlopen
