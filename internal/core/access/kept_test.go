package access

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// memoryFolder is a private folder with one or more items.
type memoryFolder struct {
	ports.PrivateStore
	items map[string]domain.KeptItem
	log   *[]string
	fail  error
	// damaged is what Verify finds.
	damaged error
}

func (f *memoryFolder) Verify(context.Context, string) error { return f.damaged }

func (f *memoryFolder) Kept(_ context.Context, id string) (domain.KeptItem, error) {
	item, ok := f.items[id]
	if !ok {
		return domain.KeptItem{}, domain.ErrKeptItemNotFound
	}
	return item, nil
}

func (f *memoryFolder) KeptItems(context.Context) ([]domain.KeptItem, error) {
	var all []domain.KeptItem
	for _, item := range f.items {
		all = append(all, item)
	}
	return all, f.fail
}

func (f *memoryFolder) NotePublishing(_ context.Context, id string, at time.Time) error {
	*f.log = append(*f.log, "note")
	item := f.items[id]
	item.PublishingSince = at
	f.items[id] = item
	return f.fail
}

func (f *memoryFolder) Forget(_ context.Context, id string) error {
	*f.log = append(*f.log, "forget")
	delete(f.items, id)
	return nil
}

// slowArchive is archive.org.
type slowArchive struct {
	ports.Archive
	log                           *[]string
	found, present                bool
	findErr, uploadErr, verifyErr error
	uploaded                      []domain.Item
	existing                      domain.ExistingItem
	presentErr                    error
	asked                         domain.Info
}

func (a *slowArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.asked = info
	return a.existing, a.found, a.findErr
}

func (a *slowArchive) Present(context.Context, domain.Item) (bool, error) {
	return a.present, a.presentErr
}

func (a *slowArchive) Upload(_ context.Context, item domain.Item) error {
	*a.log = append(*a.log, "upload")
	a.uploaded = append(a.uploaded, item)
	return a.uploadErr
}

func (a *slowArchive) Verify(context.Context, domain.Item) error {
	*a.log = append(*a.log, "verify")
	return a.verifyErr
}

func keptItem() domain.KeptItem {
	return domain.KeptItem{
		Item: domain.Item{Identifier: "youtube-" + video, Metadata: domain.Metadata{"title": {"T"}, "collection": {"c"}, "originalurl": {link}},
			Files: []domain.File{{Name: video + ".mkv", Path: "/private/x.mkv", Size: 100}, {Name: video + ".info.json", Path: "/private/x.json", Size: 20}}},
		Title: "T", URL: link, Site: site, VideoID: video, Extractor: "youtube", ChannelID: channel, Availability: "subscriber_only", CapturedAt: when,
	}
}

// wantAsked checks by what the archive was asked for the kept video, if it was.
func (a *slowArchive) wantAsked(t *testing.T) {
	t.Helper()
	if a.asked.ID != "" && (a.asked.ID != video || a.asked.WebpageURL != link || a.asked.Extractor != "youtube") {
		t.Errorf("the archive was asked for %+v", a.asked)
	}
}

func TestPublishKept(t *testing.T) {
	channelProof, videoProof := confirmed(domain.ConfirmChannel, channel), confirmed(domain.ConfirmVideo, video)
	publish := []domain.MembersRule{{Site: site, Channel: channel, Mode: domain.MembersPublish}}
	for _, tt := range []struct {
		name    string
		rules   []domain.MembersRule
		proofs  []domain.Confirmation
		item    func(*domain.KeptItem)
		archive slowArchive
		charge  error
		damaged error
		log     []string
		left    bool
		err     error
	}{
		{name: "confirmed channel", rules: publish, proofs: []domain.Confirmation{channelProof}, log: []string{"note", "charge 120", "upload", "verify", "forget"}},
		{name: "confirmed video", proofs: []domain.Confirmation{videoProof}, log: []string{"note", "charge 120", "upload", "verify", "forget"}},
		{name: "not confirmed", left: true, err: ErrConfirmationNeeded},
		{name: "confirmation for another channel", proofs: []domain.Confirmation{channelProof}, item: func(k *domain.KeptItem) { k.ChannelID = other }, left: true, err: ErrConfirmationNeeded},
		{name: "a changed availability opens nothing", item: func(k *domain.KeptItem) { k.Availability = "public" }, left: true, err: ErrConfirmationNeeded},
		{name: "somebody else has the item", proofs: []domain.Confirmation{videoProof}, archive: slowArchive{found: true}, left: true, err: domain.ErrAlreadyArchived},
		{name: "an interrupted upload goes on", proofs: []domain.Confirmation{videoProof}, item: func(k *domain.KeptItem) { k.PublishingSince = when.Add(-time.Hour) },
			archive: slowArchive{found: true}, log: []string{"note", "charge 120", "upload", "verify", "forget"}},
		{name: "everything had arrived", proofs: []domain.Confirmation{videoProof}, item: func(k *domain.KeptItem) { k.PublishingSince = when },
			archive: slowArchive{found: true, present: true}, log: []string{"forget"}},
		{name: "the archive does not answer", proofs: []domain.Confirmation{videoProof}, archive: slowArchive{findErr: errStore}, left: true, err: errStore},
		{name: "other content under the name", proofs: []domain.Confirmation{videoProof}, item: func(k *domain.KeptItem) { k.PublishingSince = when },
			archive: slowArchive{found: true, presentErr: domain.ErrRemoteFileDiffers}, left: true, err: domain.ErrRemoteFileDiffers},
		{name: "data cap", proofs: []domain.Confirmation{videoProof}, charge: domain.ErrDataCap, log: []string{"note", "charge 120"}, left: true, err: domain.ErrDataCap},
		{name: "a file has changed", proofs: []domain.Confirmation{videoProof}, damaged: domain.ErrKeptItemDamaged, left: true, err: domain.ErrKeptItemDamaged},
		{name: "upload fails", proofs: []domain.Confirmation{videoProof}, archive: slowArchive{uploadErr: errStore}, log: []string{"note", "charge 120", "upload"}, left: true, err: errStore},
		{name: "verification fails", proofs: []domain.Confirmation{videoProof}, archive: slowArchive{verifyErr: errStore}, log: []string{"note", "charge 120", "upload", "verify"}, left: true, err: errStore},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := keptItem()
			if tt.item != nil {
				tt.item(&item)
			}
			var log []string
			folder := &memoryFolder{items: map[string]domain.KeptItem{item.Identifier: item}, log: &log, damaged: tt.damaged}
			tt.archive.log = &log
			kept := &Kept{Folder: folder, Archive: &tt.archive, Rules: &memoryRules{all: domain.MembersRules{Rules: tt.rules, Confirmations: tt.proofs}},
				Charge: func(_ context.Context, bytes int64) error {
					log = append(log, "charge 120")
					if bytes != 120 {
						t.Errorf("charged %d bytes", bytes)
					}
					return tt.charge
				},
				Now: func() time.Time { return when }}
			url, err := kept.Publish(t.Context(), admin(), item.Identifier)
			if !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if !slices.Equal(log, tt.log) {
				t.Errorf("steps %q, want %q", log, tt.log)
			}
			if _, left := folder.items[item.Identifier]; left != tt.left {
				t.Errorf("still in the folder: %t, want %t", left, tt.left)
			}
			if err == nil && url != "https://archive.org/details/"+item.Identifier {
				t.Errorf("url = %q", url)
			}
			for _, uploaded := range tt.archive.uploaded {
				if uploaded.Metadata.Get("collection") != "c" || len(uploaded.Files) != 2 {
					t.Errorf("uploaded %+v", uploaded)
				}
			}
			if tt.err != ErrConfirmationNeeded {
				tt.archive.wantAsked(t)
			}
		})
	}
}

func TestKeptIsForAdministrators(t *testing.T) {
	var log []string
	item := keptItem()
	folder := &memoryFolder{items: map[string]domain.KeptItem{item.Identifier: item}, log: &log}
	kept := &Kept{Folder: folder, Archive: &slowArchive{log: &log}, Rules: &memoryRules{}}
	user := Actor{Owner: domain.OwnerOf(7), Name: "user"}
	if _, err := kept.List(t.Context(), user); !errors.Is(err, ErrAdminOnly) {
		t.Errorf("list: %v", err)
	}
	if _, err := kept.Publish(t.Context(), user, item.Identifier); !errors.Is(err, ErrAdminOnly) {
		t.Errorf("publish: %v", err)
	}
	if err := kept.Remove(t.Context(), user, item.Identifier); !errors.Is(err, ErrAdminOnly) || len(folder.items) != 1 {
		t.Errorf("remove: %v", err)
	}
	if _, err := kept.Publish(t.Context(), admin(), "unknown"); !errors.Is(err, domain.ErrKeptItemNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	listed, err := kept.List(t.Context(), admin())
	if err != nil || len(listed) != 1 || listed[0].Confirmed || TargetOf(listed[0].KeptItem) != (Target{Site: site, Video: video, Title: "T"}) {
		t.Errorf("list = %+v, %v", listed, err)
	}
	if err := kept.Remove(t.Context(), admin(), item.Identifier); err != nil || len(folder.items) != 0 {
		t.Errorf("remove: %v", err)
	}
}

func TestKeepItem(t *testing.T) {
	info := domain.Info{ID: video, Extractor: "youtube", Title: "T", ChannelID: channel, Channel: "Name", AgeLimit: 18, WebpageURL: link}
	got := KeepItem(domain.OwnerOf(7), "https://youtu.be/"+video, info, Members, domain.Item{Identifier: "youtube-" + video}, when)
	want := domain.KeptItem{Item: domain.Item{Identifier: "youtube-" + video}, Title: "T", URL: link, Site: site, VideoID: video,
		Extractor: "youtube", ChannelID: channel, Channel: "Name", Availability: "subscriber_only", AgeLimit: 18, OwnerID: 7, CapturedAt: when}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	stream := KeepItem(domain.OwnerOf(7), "https://www.twitch.tv/chan", domain.Info{ID: "1", UploaderID: "chan", Uploader: "Chan"}, Unclear, domain.Item{}, when)
	if stream.ChannelID != "chan" || stream.Channel != "Chan" || stream.Availability != "private" {
		t.Errorf("Twitch: %+v", stream)
	}
}

// A question to archive.org goes to a third party, so it names the video as the item does:
// without a token.
func TestKeptVideoIsLookedForWithoutItsToken(t *testing.T) {
	item := keptItem()
	item.URL = "https://user:secret@videos.example/club/film?access_token=secret#secret"
	for original, want := range map[string]string{
		"https://videos.example/club/film": "https://videos.example/club/film", "": "https://videos.example/club/film",
	} {
		item.Metadata = domain.Metadata{"originalurl": {original}}
		archive := &slowArchive{log: new([]string)}
		if _, err := (&Kept{Archive: archive}).arrived(t.Context(), item); err != nil || archive.asked.WebpageURL != want {
			t.Errorf("asked for %q, %v; want %q", archive.asked.WebpageURL, err, want)
		}
	}
}
