package main

import "time"

// The first volume is the representative cover on both public pages.
// Always seed it from the saved snapshot, even if HEAD or the default color changed.
type coverPreview struct {
	Owner        string `json:"owner"`
	Name         string `json:"name"`
	Color        string `json:"color,omitempty"`
	OrnamentPath string `json:"ornamentPath,omitempty"`
	Date         string `json:"date,omitempty"`
	Volumes      int    `json:"volumes"`
}

func (job repositoryJob) frontCover() *coverPreview {
	if job.status != "ready" || job.printFileCount == 0 || job.options.CoverColor == "" || job.commitSHA == "" {
		return nil
	}
	owner, name := coverNames(job.repository)
	preview := &coverPreview{Owner: owner, Name: name, Volumes: job.printFileCount, Color: job.options.CoverColor}
	preview.OrnamentPath = makeOrnament(job.repository, job.commitSHA, 1).svgPath()
	if date, err := time.Parse(time.RFC3339, job.commitDate); err == nil {
		preview.Date = date.UTC().Format("January 2006")
	}
	return preview
}
