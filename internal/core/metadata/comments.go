package metadata

// publicCommentKeys hold what the writer of a comment typed, is called or is
// known as on the page, and what links a reply to its comment. An address in
// there is part of the comment and not the downloader's.
var publicCommentKeys = map[string]bool{
	"id":         true,
	"parent":     true,
	"text":       true,
	"html":       true,
	"author":     true,
	"author_id":  true,
	"_time_text": true,
}

// ScrubComment removes private data from one comment of an info.json, in place,
// by the same rules as Scrub. The text, the names and the IDs of the comment
// stay as they are.
func ScrubComment(comment map[string]any) map[string]any {
	public := make(map[string]string, len(publicCommentKeys))
	for key := range publicCommentKeys {
		if value, isText := comment[key].(string); isText {
			public[key] = value
			delete(comment, key)
		}
	}
	scrubObject("comment", comment)
	for key, value := range public {
		comment[key] = value
	}
	return comment
}

// scrubComments cleans the value of an info.json's "comments".
func scrubComments(value any) any {
	list, ok := value.([]any)
	if !ok {
		return scrubValue("comments", value)
	}
	for i, element := range list {
		if comment, ok := element.(map[string]any); ok {
			list[i] = ScrubComment(comment)
		} else {
			list[i] = scrubValue("comments", element)
		}
	}
	return list
}
