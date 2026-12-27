package snapshot

import (
	"net/url"
	"time"

	apiv1 "sourcebound/api/v1"
	sourcepkg "sourcebound/internal/source"
)

func SnapshotPageURL(id string) string {
	return "/snapshot.html?id=" + url.QueryEscape(id)
}

func (job Job) APIMessage() *apiv1.RepositoryJob {
	message := &apiv1.RepositoryJob{
		BookTitle:     job.options.BookTitle,
		Id:            job.Id,
		RepositoryUrl: sourcepkg.RepositorySourceURL(job.Repository),
		Status:        job.Status,
		Permalink:     SnapshotPageURL(job.Id),
		Error:         job.message,
		CreatedAt:     time.Unix(job.createdAt, 0).UTC().Format(time.RFC3339),
		SourceFiles:   int32(job.sourceFiles),
		SkippedFiles:  int32(job.skippedFiles),
		Branch:        job.branch,
		CommitSha:     job.CommitSHA,
		CommitDate:    job.commitDate,
		Edition:       job.options.Mode,
		CoverColor:    job.options.CoverColor,
		OmittedFiles:  job.omitted,
	}
	if job.finishedAt.Valid {
		message.FinishedAt = time.Unix(job.finishedAt.Int64, 0).UTC().Format(time.RFC3339)
	}
	for i, pages := range job.VolumePages {
		message.Volumes = append(message.Volumes, &apiv1.RepositoryVolume{
			Number: int32(i + 1), Pages: int32(pages), PdfUrl: PrintFilePath(job.Id, i+1) + "/interior.pdf",
		})
	}
	return message
}
