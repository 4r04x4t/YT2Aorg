package ytdlp

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestProgressNamesTheFile(t *testing.T) {
	t.Parallel()

	var reports []ports.TransferProgress
	ctx := ports.WithProgress(t.Context(), func(p ports.TransferProgress) { reports = append(reports, p) })
	joined := &transfer{opts: &Options{}}
	joined.report = func(p Progress) { joined.passOn(ctx, p) }
	joined.outputLine(selectedPrefix + `"/work/abc.mkv" [{"format_id": "137", "ext": "mp4"}, {"format_id": "140", "ext": "m4a"}]`)
	for _, line := range []string{
		"yt2aorg-progress downloading 5 10 NA 2.5 2 137", "yt2aorg-progress downloading 1 NA 7 NA NA 140",
		"yt2aorg-progress downloading 1 1 NA NA NA NA", "yt2aorg-progress downloading 3 NA NA NA NA 999", "noise",
	} {
		joined.outputLine(line)
	}
	single := &transfer{opts: &Options{}}
	single.report = func(p Progress) { single.passOn(ctx, p) }
	single.outputLine(selectedPrefix + `"/work/abc.mp4" null`)
	single.outputLine("yt2aorg-progress finished 3 3 NA NA NA http-720")
	want := []ports.TransferProgress{
		{Step: ports.StepDownload, File: "abc.f137.mp4", Done: 5, Total: 10, BytesPerSecond: 2.5, Left: 2 * time.Second},
		{Step: ports.StepDownload, File: "abc.f140.m4a", Done: 1, Total: 7, Estimated: true},
		{Step: ports.StepDownload, Done: 3},
		{Step: ports.StepDownload, File: "abc.mp4", Done: 3, Total: 3},
	}
	if len(reports) != len(want) {
		t.Fatalf("reports = %+v", reports)
	}
	for at := range want {
		if reports[at] != want[at] {
			t.Errorf("report %d = %+v, want %+v", at, reports[at], want[at])
		}
	}
}
