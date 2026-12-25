# Sites

YT2Aorg takes links of every site that [yt-dlp](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md)
supports. What it can do depends on the site:

| | YouTube | [Twitch](twitch.md) | Other sites |
|---|---|---|---|
| Single videos | yes | past broadcasts, highlights, uploads, clips | yes |
| Whole channels | videos, Shorts, streams, playlists and more | broadcasts, highlights, uploads, clips | when yt-dlp can list them |
| [Watched channels](channels.md) | with the channel's feed, every few minutes | with the channel's list, every few minutes | the page is listed again at every check |
| Running streams | recorded, from the beginning if YouTube still has it | archived after the end when Twitch keeps them, otherwise recorded from now on | recorded when yt-dlp says that they run |
| [Chat](comments-and-chat.md) | live and as a replay | of past broadcasts | no |
| [Comments](comments-and-chat.md) | yes | there are none | when yt-dlp can read them |
| Who can watch it | YouTube says so. Public and unlisted videos are archived. | Twitch says when a video is for subscribers only. | Most sites do not say. What can be watched without a login is archived. |

On every site, a video that is age-restricted or shown only after a login needs [a login that you save](login-sessions.md).
Videos for members, for subscribers and private ones are skipped, unless an administrator
[chooses otherwise](login-sessions.md#members-only-premium-and-private-videos) for the channel.

The channel's or the video's owner decides about publication. Archive only what you may share.
