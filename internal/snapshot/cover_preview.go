package snapshot

import (
	"time"

	apiv1 "sourcebound/api/v1"
	coverpkg "sourcebound/internal/cover"
)

// The first volume is the representative cover on public pages.
// Always seed it from the saved snapshot, even if HEAD or the default color changed.
func (job Job) FrontCover() *apiv1.CoverPreview {
	if job.Status != "ready" || job.PrintFileCount == 0 || job.options.CoverColor == "" || job.CommitSHA == "" {
		return nil
	}
	owner, name := coverpkg.CoverNames(job.Repository)
	if job.options.BookTitle != "" {
		name = job.options.BookTitle
	}
	preview := &apiv1.CoverPreview{Owner: owner, Name: name, Volumes: int32(job.PrintFileCount), Color: job.options.CoverColor}
	preview.OrnamentPath = coverpkg.MakeOrnament(job.Repository, job.CommitSHA, 1).SvgPath()
	if date, err := time.Parse(time.RFC3339, job.commitDate); err == nil {
		preview.Date = date.UTC().Format("January 2006")
	}
	return preview
}
