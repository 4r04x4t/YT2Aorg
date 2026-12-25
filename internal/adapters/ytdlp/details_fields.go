package ytdlp

import "strings"

// detailFields are the fields of info.json that yt-dlp documents or writes for
// YouTube and Twitch, without the media addresses of the selected format, which
// have expired when anybody reads the file.
func detailFields() string {
	return strings.Join([]string{
		"id,display_id,title,fulltitle,alt_title,description,extractor,extractor_key,ext,direct,media_type",
		"webpage_url,webpage_url_basename,webpage_url_domain,thumbnail,thumbnails",
		"uploader,uploader_id,uploader_url,creator,creators,channel,channel_id,channel_url,channel_follower_count,channel_is_verified",
		"license,location,language,categories,tags,cast,age_limit,availability,playable_in_embed",
		"timestamp,upload_date,release_timestamp,release_date,release_year,modified_timestamp,modified_date",
		"live_status,is_live,was_live,duration,duration_string,start_time,end_time,chapters,heatmap",
		"view_count,concurrent_view_count,like_count,dislike_count,repost_count,save_count,average_rating,comment_count",
		"series,series_id,season,season_number,season_id,episode,episode_number,episode_id,chapter,chapter_number,chapter_id",
		"track,track_number,track_id,artist,artists,composer,composers,genre,genres,album,album_type,album_artist,album_artists,disc_number",
		"format,format_id,format_note,resolution,width,height,aspect_ratio,fps,dynamic_range,vcodec,acodec,tbr,vbr,abr,asr,audio_channels",
		"subtitles,automatic_captions,_old_archive_ids,_format_sort_fields,epoch",
	}, ",")
}

// detailFormatFields describe one format. "fragments" is not among them.
func detailFormatFields() string {
	return "format_id,format,format_note,ext,container,protocol,language,language_preference,quality,source_preference,has_drm," +
		"resolution,width,height,aspect_ratio,fps,dynamic_range,vcodec,acodec,video_ext,audio_ext,tbr,vbr,abr,asr,audio_channels," +
		"filesize,filesize_approx,available_at,rows,columns"
}
