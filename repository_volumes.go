package main

import (
	"context"
	"errors"
	"time"
)

const (
	minPaperbackPages = 32
	maxPaperbackPages = 800
)

type repositoryVolume struct {
	printInterior, printCover []byte
	printPages                int
}

type volumeLayout struct {
	pages    []sourcePage
	contents []bookEntry
}

func planVolumesWithNotices(pages []sourcePage, contents []bookEntry, notices repositoryNoticeIndex, repeat bool) []volumeLayout {
	limit := maxPaperbackPages - bookClosingPages - len(notices.appendix(contents, pages))
	if len(pages)+bookFrontPagesForRows(bookContentsRowCount(contents)) <= limit {
		return []volumeLayout{{pages: pages, contents: contents}}
	}
	repeat = repeat && len(contents) > 1
	var volumes []volumeLayout
	start, file := 0, 0
	var readmePages []sourcePage
	var readme bookEntry
	readmeRows := 0
	if repeat {
		readmeRows = bookContentsRowCount(contents[:1])
		readme = contents[0]
		readmePages = pages[:readme.pages]
		start, file = readme.pages, 1
	}
	for start < len(pages) {
		end := start
		var entries []bookEntry
		if repeat {
			entries = append(entries, readme)
		}
		contentsRows := readmeRows
		volumeNotices := notices.volume()
		if repeat {
			volumeNotices.addFile(readme.path, nil)
		}
		for file < len(contents) {
			entry := contents[file]
			fileEnd := entry.start + entry.pages
			remaining := fileEnd - end
			entryRows := len(bookPathRows(entry.path)) + 1
			volumeNotices.addFile(entry.path, nil)
			available := maxPaperbackPages - bookClosingPages - volumeNotices.pages() - bookFrontPagesForRows(contentsRows+entryRows) - len(readmePages) - (end - start)
			if available <= 0 {
				break
			}
			// Move a file to the next volume if it fits there in full.
			if end > start && remaining > available {
				nextNotices := notices.volume()
				if repeat {
					nextNotices.addFile(readme.path, nil)
				}
				nextNotices.addFile(entry.path, nil)
				nextCapacity := maxPaperbackPages - bookClosingPages - nextNotices.pages() - len(readmePages) -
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

func renderRepositoryVolumes(ctx context.Context, files []sourceFile, edition *repositoryEdition, notices repositoryNoticeIndex) ([]repositoryVolume, error) {
	readme := -1
	if edition.repeatReadme {
		readme = readmeIndex(files, isZipSource(edition.repository))
		files = promoteSourceFile(files, readme)
	}
	pages, contents, err := paginateFiles(files)
	if err != nil {
		return nil, err
	}
	layouts := planVolumesWithNotices(pages, contents, notices, readme >= 0)
	if len(layouts) == 0 {
		return nil, errors.New("README and notices leave no room for source pages in a volume")
	}
	volumes := make([]repositoryVolume, 0, len(layouts))
	generated := time.Now().UTC()
	for i, layout := range layouts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Reuse one selected image for this volume's download, interior and cover.
		volumeEdition := *edition
		volumeEdition.generated = generated
		if edition.loadArtwork != nil {
			volumeEdition.artwork, err = edition.loadArtwork(ctx)
			if err != nil {
				return nil, err
			}
		}
		appendix := notices.appendix(layout.contents, layout.pages)
		pageCount := bookClosingPages + len(layout.pages) + bookFrontPagesForRows(bookContentsRowCount(layout.contents)) + len(appendix)
		// Keep only padding needed to meet Lulu's minimum interior length in
		// the PDF. Lulu adds any final pages needed to reach a multiple of four
		// during print processing, so those pages need not appear in downloads.
		renderPadding := max(0, minPaperbackPages-pageCount)
		volume := repositoryVolume{printPages: (max(minPaperbackPages, pageCount+renderPadding) + 3) / 4 * 4}
		volume.printInterior, err = renderPages(layout.pages, layout.contents, &volumeEdition, i+1, len(layouts),
			renderPadding, paperbackBleed, appendix)
		if err != nil {
			return nil, err
		}
		volume.printCover, err = renderPaperbackCover(volumeEdition, i+1, len(layouts), volume.printPages)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, volume)
	}
	return volumes, nil
}
