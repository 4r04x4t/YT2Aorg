package app

import (
	"maps"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/privatestore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// An upload is interrupted, and before the job goes on, the creator closes the video.
// Nothing more is published without a confirmation, whether the page says it or only
// the metadata that comes with the new download.
func TestInterruptedUploadOfAVideoThatWasClosed(t *testing.T) {
	t.Parallel()
	for _, availability := range []string{"subscriber_only", "private"} {
		for mode, want := range map[domain.MembersMode]string{
			domain.MembersSkip: "", domain.MembersKeepPrivate: keptPrivateKind, domain.MembersPublish: "",
		} {
			for _, late := range []bool{false, true} {
				name := availability + ", " + string(mode)
				if late {
					name += ", seen in the download"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					want := want // the other subtests run at the same time
					r := newRecovery(t)
					r.cutOff(".info.json", true)
					before := r.site.files()
					if len(before) == 0 {
						t.Fatal("nothing was uploaded before the interruption")
					}
					r.choose(mode)
					folder := privatestore.New(filepath.Join(t.TempDir(), "private"))
					r.cfg.Closed, r.cfg.ClosedLate = availability, late
					r.adjust = func(w *worker) {
						guard := &access.Guard{Sessions: w.store, Rules: w.store, Now: w.Now}
						w.Access, w.archiver.Access, w.archiver.Private = guard, guard, folder
						w.RuntimeFetch.CookiesFile = "/session/cookies.txt" // sees everything
					}
					job := r.settle()
					if mode == domain.MembersPublish {
						r.requireArchived(job)
						return
					}
					if mode == domain.MembersSkip {
						want = map[string]string{"subscriber_only": "members_only", "private": "private_content"}[availability]
					}
					requireKind(t, job, domain.JobSkipped, want)
					if after := r.site.files(); !maps.Equal(before, after) {
						t.Errorf("the item went from %v to %v", before, after)
					}
					if kept, err := folder.Has(t.Context(), recoveryItem); err != nil || kept != (mode == domain.MembersKeepPrivate) {
						t.Errorf("kept = %t, %v", kept, err)
					}
				})
			}
		}
	}
}

// choose records what an administrator wants for the closed videos of the channel.
func (r *recovery) choose(mode domain.MembersMode) {
	r.t.Helper()
	store := r.openStore()
	defer func() { _ = store.Close() }()
	choices := &access.Choices{Store: store}
	actor := access.Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator", Interface: "cli"}
	target := access.Target{Site: "youtube.com", Channel: testChannel}
	var err error
	if mode == domain.MembersPublish {
		_, err = choices.Publish(r.t.Context(), actor, target, "en", choices.Statement("en", target))
	} else {
		err = choices.Choose(r.t.Context(), actor, target, mode)
	}
	if err != nil {
		r.t.Fatal(err)
	}
}
