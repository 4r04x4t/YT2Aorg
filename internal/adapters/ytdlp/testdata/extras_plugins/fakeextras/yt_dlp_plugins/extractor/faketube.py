"""Test extractor for extras_integration_test.go.

It runs yt-dlp's own YouTube comment code, with every answer of YouTube's API
made up here, so that nothing is requested. An update of yt-dlp that changes how
that code reports lost comments breaks the tests.
"""

from yt_dlp.extractor.youtube import YoutubeIE
from yt_dlp.utils import NO_DEFAULT


def _token(token):
    return {'continuationItemRenderer': {'continuationEndpoint': {'continuationCommand': {'token': token}}}}


def _comment(comment_id, replies=None):
    comment = {'commentRenderer': {
        'commentId': comment_id, 'contentText': {'runs': [{'text': f'text of {comment_id}'}]}, 'authorText': {'simpleText': '@a'}}}
    if '.' in comment_id:
        return comment
    thread = {'comment': comment}
    if replies:
        thread['replies'] = {'commentRepliesRenderer': {'contents': [_token(replies)]}}
    return {'commentThreadRenderer': thread}


def _page(*items):
    return {'onResponseReceivedEndpoints': [{'reloadContinuationItemsCommand': {'continuationItems': list(items)}}]}


_WITHOUT_DATA = {'responseContext': {}}


class FakeTubeIE(YoutubeIE):
    IE_NAME = 'faketube'
    _VALID_URL = r'http://127\.0\.0\.1:\d+/tube/(?P<id>\w+)$'

    def _real_initialize(self):
        pass

    def _configuration_arg(self, key, default=NO_DEFAULT, *, ie_key=None, casesense=False):
        return super()._configuration_arg(key, default, ie_key='youtube', casesense=casesense)

    def _real_extract(self, url):
        video_id = self._problem = self._match_id(url)
        section = [{'itemSectionRenderer': {'sectionIdentifier': 'comment-item-section', 'contents': [_token('header')]}}]
        return {
            'id': video_id, 'title': 'Fake', 'comment_count': 4000, 'formats': [{'format_id': 'v', 'url': url, 'ext': 'mp4'}],
            '__post_extractor': self.extract_comments({}, video_id, section, ''),
        }

    def _call_api(self, ep, query, video_id, **kwargs):
        problem, token = self._problem, query['continuation']
        if token == 'header':
            menu = [{'title': name, 'serviceEndpoint': {'continuationCommand': {'token': name}}} for name in ('top', 'new')]
            return _WITHOUT_DATA if problem == 'nothing' else _page({'commentsHeaderRenderer': {
                'countText': {'runs': [{'text': '4,000'}]}, 'sortMenu': {'sortFilterSubMenuRenderer': {'subMenuItems': menu}}}})
        if token == 'replies':
            return _WITHOUT_DATA if problem == 'thread' else _page(*(_comment(f'{self._order}1.{i}') for i in range(12)))
        if token == 'second':
            if problem == 'page':
                return _WITHOUT_DATA
            return _page(_comment(f'{self._order}1' if problem == 'looping' else f'{self._order}3'), _token('third'))
        if token == 'third':
            return _page(_comment(f'{self._order}4'))
        self._order = token
        return _page(_comment(f'{token}1', 'replies'), _comment(f'{token}2'), _token('second'))
