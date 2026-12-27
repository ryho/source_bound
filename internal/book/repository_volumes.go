package book

import (
	"context"
	"errors"
	"time"

	coverpkg "sourcebound/internal/cover"
	sourcepkg "sourcebound/internal/source"
)

const (
	minPaperbackPages = 32
	maxPaperbackPages = 800
)

type RepositoryVolume struct {
	PrintInterior, PrintCover []byte
	PrintPages                int
}

type volumeLayout struct {
	pages    []sourcePage
	contents []BookEntry
}

func planVolumesWithNotices(pages []sourcePage, contents []BookEntry, notices repositoryNoticeIndex, repeat bool) []volumeLayout {
	limit := maxPaperbackPages - BookClosingPages - len(notices.Appendix(contents, pages))
	if len(pages)+bookFrontPagesForRows(bookContentsRowCount(contents)) <= limit {
		return []volumeLayout{{pages: pages, contents: contents}}
	}
	repeat = repeat && len(contents) > 1
	var volumes []volumeLayout
	start, file := 0, 0
	var readmePages []sourcePage
	var readme BookEntry
	readmeRows := 0
	if repeat {
		readmeRows = bookContentsRowCount(contents[:1])
		readme = contents[0]
		readmePages = pages[:readme.pages]
		start, file = readme.pages, 1
	}
	for start < len(pages) {
		end := start
		var entries []BookEntry
		if repeat {
			entries = append(entries, readme)
		}
		contentsRows := readmeRows
		volumeNotices := notices.volume()
		if repeat {
			volumeNotices.addFile(readme.Path, nil)
		}
		for file < len(contents) {
			entry := contents[file]
			fileEnd := entry.start + entry.pages
			remaining := fileEnd - end
			entryRows := len(bookPathRows(entry.Path)) + 1
			volumeNotices.addFile(entry.Path, nil)
			available := maxPaperbackPages - BookClosingPages - volumeNotices.pages() - bookFrontPagesForRows(contentsRows+entryRows) - len(readmePages) - (end - start)
			if available <= 0 {
				break
			}
			// Move a file to the next volume if it fits there in full.
			if end > start && remaining > available {
				nextNotices := notices.volume()
				if repeat {
					nextNotices.addFile(readme.Path, nil)
				}
				nextNotices.addFile(entry.Path, nil)
				nextCapacity := maxPaperbackPages - BookClosingPages - nextNotices.pages() - len(readmePages) -
					bookFrontPagesForRows(readmeRows+entryRows)
				if remaining <= nextCapacity {
					break
				}
			}
			entry.start = len(readmePages) + end - start
			entry.pages = min(remaining, available)
			entries = append(entries, entry)
			contentsRows += entryRows
			end += entry.pages
			if end < fileEnd {
				break
			}
			file++
		}
		if end == start {
			return nil
		}
		volumePages := pages[start:end]
		if repeat {
			volumePages = append(append([]sourcePage(nil), readmePages...), volumePages...)
		}
		volumes = append(volumes, volumeLayout{pages: volumePages, contents: entries})
		start = end
	}
	return volumes
}

func RenderRepositoryVolumes(ctx context.Context, files []sourcepkg.SourceFile, edition *sourcepkg.RepositoryEdition, notices repositoryNoticeIndex) ([]RepositoryVolume, error) {
	readme := -1
	if edition.RepeatReadme {
		readme = readmeIndex(files, sourcepkg.IsZipSource(edition.Repository))
		files = promoteSourceFile(files, readme)
	}
	pages, contents, err := PaginateFiles(files)
	if err != nil {
		return nil, err
	}
	layouts := planVolumesWithNotices(pages, contents, notices, readme >= 0)
	if len(layouts) == 0 {
		return nil, errors.New("README and notices leave no room for source pages in a volume")
	}
	volumes := make([]RepositoryVolume, 0, len(layouts))
	generated := time.Now().UTC()
	for i, layout := range layouts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		volumeEdition := *edition
		volumeEdition.Generated = generated
		appendix := notices.Appendix(layout.contents, layout.pages)
		pageCount := BookClosingPages + len(layout.pages) + bookFrontPagesForRows(bookContentsRowCount(layout.contents)) + len(appendix)
		// Keep only padding needed to meet Lulu's minimum interior length in
		// the PDF. Lulu adds any final pages needed to reach a multiple of four
		// during print processing, so those pages need not appear in downloads.
		renderPadding := max(0, minPaperbackPages-pageCount)
		volume := RepositoryVolume{PrintPages: (max(minPaperbackPages, pageCount+renderPadding) + 3) / 4 * 4}
		volume.PrintInterior, err = RenderPages(layout.pages, layout.contents, &volumeEdition, i+1, len(layouts),
			renderPadding, coverpkg.PaperbackBleed, appendix)
		if err != nil {
			return nil, err
		}
		volume.PrintCover, err = coverpkg.RenderPaperbackCover(volumeEdition, i+1, len(layouts), volume.PrintPages)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, volume)
	}
	return volumes, nil
}
