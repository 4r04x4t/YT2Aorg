/**
 * What the API sends; see section 7 of the specification and the contract examples in
 * internal/adapters/web/testdata/contract. Fields that are not named here must be ignored.
 *
 * @typedef {{code: string, field: string | null, params: Record<string, string | number>}} ErrorBody
 * @typedef {{id: number, local: boolean}} Owner
 *
 * @typedef {object} Session
 * @property {{id: number, local: boolean, role: 'admin' | 'user'}} user
 * @property {string} csrf
 * @property {string | null} language
 * @property {string[]} languages
 * @property {string} expires_at
 * @property {number} sessions
 * @property {string} version
 * @property {string} build
 * @property {string} time_zone
 * @property {string | null} default_collection
 * @property {DefaultExtras} default_extras
 * @property {number} retention_days
 * @property {{links: number, list_bytes: number, entries_per_link: number, queued_jobs: number, previews: number, channel_interval_seconds: number}} limits
 *
 * @typedef {{busy: number, total: number}} Workers
 *
 * @typedef {object} ServerState
 * @property {string} version
 * @property {string} started_at
 * @property {string} time
 * @property {boolean} ready the setup was completed, so the queue runs
 * @property {boolean} look_up links can be looked up now
 * @property {'running' | 'paused' | 'held'} queue
 * @property {'uploads_held' | 'archive_keys' | 'cookies_file' | 'disk_full' | 'route_down' | 'archive_spam' | null} hold
 * @property {boolean} telegram
 * @property {{video: Workers, live: Workers}} workers
 *
 * @typedef {{code: string, severity: 'error' | 'warning' | 'info', count: number | null, params: Record<string, string | number | string[]>}} NoticeData
 *
 * @typedef {object} Overview
 * @property {ServerState} server
 * @property {NoticeData[]} notices
 * @property {{free_bytes: number, reserve_bytes: number} | null} disk
 * @property {{limit_bytes: number, used_bytes: number, period: 'day' | 'month', resets_at: string} | null} data_cap
 * @property {{queued: number, active: number, blocked: number, needs_session: number, failed: number, done: number, skipped: number, cancelled: number} | null} counts
 * @property {Job[]} running
 * @property {Job[]} recent
 *
 * @typedef {'queued' | 'leased' | 'downloading' | 'uploading' | 'verifying' | 'done' | 'failed' | 'skipped' | 'blocked' | 'needs_session' | 'cancelled'} JobState
 *
 * @typedef {object} Progress
 * @property {'download' | 'record' | 'upload'} step
 * @property {string} file
 * @property {number} done_bytes
 * @property {number | null} total_bytes
 * @property {boolean} total_estimated
 * @property {number | null} bytes_per_second
 * @property {number | null} seconds_left
 * @property {string} updated_at
 *
 * @typedef {{key: string, on_hold: boolean, continues: boolean, command: string | null, detail: string | null}} Problem
 * @typedef {{parts_uploaded: number, from_start: boolean, first_captured_at: string | null}} Live
 *
 * @typedef {object} Job
 * @property {string} id
 * @property {string} url
 * @property {string | null} title
 * @property {string} site
 * @property {'video' | 'live'} kind
 * @property {JobState} state
 * @property {string | null} collection
 * @property {'mux' | 'separate'} streams
 * @property {string | null} identifier
 * @property {string | null} item_url
 * @property {number} attempts
 * @property {number} max_attempts
 * @property {string | null} next_run_at
 * @property {Problem | null} problem
 * @property {boolean} can_retry
 * @property {boolean} can_cancel
 * @property {Owner} owner
 * @property {Progress | null} progress
 * @property {string} created_at
 * @property {string} updated_at
 * @property {string | null} started_at
 * @property {string | null} finished_at
 * @property {Live | null} [live] only at the address of the job itself
 * @property {JobExtras} [extras] only at the address of the job itself
 *
 * @typedef {{id: string, state: 'ready' | 'missing' | 'rejected', required: boolean, detail: string | null, free_bytes: number | null, commands: string[]}} SetupItem
 * @typedef {{ready: boolean, checked_at: string, items: SetupItem[]}} Setup
 *
 * @typedef {{state: 'missing' | 'accepted' | 'unknown' | 'rejected', source: 'file' | 'environment' | null, path: string | null, command: string | null}} KeysState
 *
 * @typedef {object} PreviewVideo
 * @property {string} url
 * @property {string | null} title
 * @property {string} site
 * @property {'video' | 'live'} kind
 * @property {boolean} checked
 * @property {number | null} duration_seconds
 * @property {number | null} size_bytes
 * @property {string | null} item_url the video is on archive.org already
 * @property {string | null} job_id a job archived only a part of the video and can add the rest
 * @property {{code: string, params: Record<string, string | number>}[]} notes
 *
 * @typedef {'off' | 'top' | 'all'} CommentMode
 * @typedef {'off' | 'messages' | 'messages+avatars'} ChatMode
 *
 * @typedef {{comments: CommentMode, comment_limits: {top: number, all: number}, chat: ChatMode}} DefaultExtras what
 * the server archives next to a video when nobody chose
 *
 * @typedef {object} ExtrasFacts
 * @property {number | null} comment_count
 * @property {boolean} recording the chat is saved live
 * @property {boolean} emotes the pictures of the chat are emotes
 * @property {'site' | 'video' | null} no_comments the site or this video has none
 * @property {'site' | 'video' | null} no_chat
 *
 * @typedef {DefaultExtras & ExtrasFacts} Extras what is archived next to the videos
 *
 * @typedef {{count: number, total: number | null, cut: 'limit' | 'size' | 'room' | 'selection' | 'stopped' | 'fewer' | null}} HeldComments
 * @typedef {{events: number, last_seconds: number | null, length_seconds: number | null, avatars: boolean, emotes: boolean, missing_pictures: number, incomplete: boolean}} HeldChat
 * @typedef {{extra: 'comments' | 'chat', gap: 'missing' | 'part' | 'page' | 'pictures', reason: string, pictures: number | null}} ExtraGap
 *
 * @typedef {object} JobExtras
 * @property {Extras} plan
 * @property {{comments: HeldComments | null, chat: HeldChat | null} | null} held what the item holds, if that is known
 * @property {ExtraGap[]} gaps what it lacks
 *
 * @typedef {{started_at: string | null, earliest: string, latest: string}} Deletion
 *
 * @typedef {{link: string, code: string, params: Record<string, string | number>, command: string | null}} RefusedLink
 *
 * @typedef {object} Preview
 * @property {string} id
 * @property {'checking' | 'ready' | 'archived' | 'empty' | 'interrupted'} state
 * @property {number} links_total
 * @property {number} links_checked
 * @property {number} links_accepted
 * @property {number} video_count
 * @property {number} open_count the videos that need a job
 * @property {number} archived_count
 * @property {boolean} archived_unsure archive.org did not answer for every video
 * @property {number | null} size_bytes
 * @property {number | null} duration_seconds
 * @property {PreviewVideo[]} videos
 * @property {number} videos_more
 * @property {RefusedLink[]} refused
 * @property {number} refused_more
 * @property {string | null} collection
 * @property {boolean} collection_required
 * @property {'mux' | 'separate'} streams
 * @property {Extras | null} extras
 * @property {Deletion | null} deletion when the site deletes the oldest of the videos
 * @property {boolean} site_deletes the site deletes these videos after a while
 * @property {{site: string, until: string}[]} pauses sites that the server leaves alone after a bot check
 * @property {string | null} expires_at
 *
 * @typedef {{queued: Job[], existing: Job[], existing_other: number, no_room: number, not_recorded: number, awaited: number, archived: number, pauses: {site: string, until: string}[]}} ArchiveResult
 *
 * @typedef {object} ChannelSettings
 * @property {string} collection
 * @property {boolean} auto
 * @property {string[]} sections
 * @property {number | null} interval_seconds
 * @property {string | null} cron
 * @property {string | null} quiet_from
 * @property {string | null} quiet_to
 * @property {number} delay_seconds
 * @property {number} daily_videos
 * @property {number} daily_bytes
 * @property {boolean} backfill
 * @property {ChatMode | ''} chat empty follows the server
 * @property {CommentMode | ''} comments empty follows the server
 *
 * @typedef {object} ChannelFacts
 * @property {string} id
 * @property {string} url
 * @property {string | null} name what the channel calls itself, as soon as the server knows it
 * @property {'automatic' | 'paused' | 'manual'} state
 * @property {boolean} paused
 * @property {{waiting: number, streams: number, members: number, unavailable: number, over_limit: number}} videos
 * @property {Deletion | null} deletion
 * @property {{code: string, failures: number, since: string} | null} trouble its checks fail again and again
 * @property {boolean} skips_streams a daily limit keeps streams from being recorded
 * @property {boolean} nobody_keeps the site and the collection both delete the videos
 * @property {Owner} owner
 * @property {string | null} last_checked_at
 * @property {string | null} next_check_at
 * @property {string} created_at
 *
 * @typedef {ChannelSettings & ChannelFacts} Channel
 *
 * @typedef {{id: string, url: string, title: string | null, state: string, published_at: string | null, updated_at: string}} ChannelVideo
 * @typedef {{id: string, state: 'checking' | 'done' | 'failed', channel: Channel | null, created: boolean, error: ErrorBody | null}} ChannelRequest
 *
 * @typedef {{key: string, value: string | null, is_default: boolean, hidden: boolean}} SettingsItem
 * @typedef {{config_file: string, config_exists: boolean, edit_command: string | null, restart_command: string | null, groups: {id: string, items: SettingsItem[]}[]}} Settings
 *
 * @typedef {object} SiteRoute
 * @property {string} name
 * @property {'direct' | 'proxy' | 'wireguard' | 'openvpn' | 'public'} kind
 * @property {string | null} via host and port of a proxy or VPN server
 * @property {'unused' | 'up' | 'down' | 'broken' | 'off'} state
 * @property {string | null} problem
 * @property {number | null} line where in its file the problem is
 * @property {string[]} ignored settings in its file that have no effect
 * @property {{site: string, until: string}[]} rests sites that asked for a bot check on it
 *
 * @typedef {{routes: SiteRoute[]}} SiteRoutes
 * @typedef {{ok: boolean, problem: string | null, address: string | null, direct_address: string | null, answer_ms: number, bytes_per_second: number | null}} SiteRouteTest
 */

export {};
