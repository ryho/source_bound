package main

import (
	"context"
	"errors"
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

func bookFrontPages(entries int) int {
	return bookFrontPagesForRows(2 * entries)
}

func planRepositoryVolumes(pages []sourcePage, contents []bookEntry, appendixPages int) []volumeLayout {
	return planVolumesWithReadme(pages, contents, appendixPages, false)
}

func planVolumesWithReadme(pages []sourcePage, contents []bookEntry, appendixPages int, repeat bool) []volumeLayout {
	limit := maxPaperbackPages - appendixPages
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
		if readme.pages+bookFrontPagesForRows(bookContentsRowCount(contents[:2])) >= limit {
			return nil
		}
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
		for file < len(contents) {
			entry := contents[file]
			fileEnd := entry.start + entry.pages
			remaining := fileEnd - end
			entryRows := len(bookPathRows(entry.path)) + 1
			available := limit - bookFrontPagesForRows(contentsRows+entryRows) - len(readmePages) - (end - start)
			if available <= 0 {
				break
			}
			// Move a file to the next volume if it fits there in full.
			if end > start && remaining > available && remaining <= limit-len(readmePages)-bookFrontPagesForRows(readmeRows+entryRows) {
				break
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

func renderRepositoryVolumes(ctx context.Context, files []sourceFile, edition *repositoryEdition, appendix [][]string) ([]repositoryVolume, error) {
	readme := -1
	if edition.repeatReadme {
		readme = readmeIndex(files, isZipSource(edition.repository))
		files = promoteSourceFile(files, readme)
	}
	pages, contents, err := paginateFiles(files, true)
	if err != nil {
		return nil, err
	}
	layouts := planVolumesWithReadme(pages, contents, len(appendix), readme >= 0)
	if len(layouts) == 0 {
		return nil, errors.New("README and notices leave no room for source pages in a volume")
	}
	volumes := make([]repositoryVolume, 0, len(layouts))
	for i, layout := range layouts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Reuse one selected image for this volume's download, interior and cover.
		volumeEdition := *edition
		if edition.loadArtwork != nil {
			volumeEdition.artwork, err = edition.loadArtwork(ctx)
			if err != nil {
				return nil, err
			}
		}
		pageCount := len(layout.pages) + bookFrontPagesForRows(bookContentsRowCount(layout.contents)) + len(appendix)
		padding := 0
		if len(layouts) > 1 {
			padding = max(0, minPaperbackPages-pageCount)
		}
		volume := repositoryVolume{printPages: (max(minPaperbackPages, pageCount+padding) + 3) / 4 * 4}
		volume.printInterior, err = renderPages(layout.pages, layout.contents, &volumeEdition, i+1, len(layouts),
			volume.printPages-pageCount, paperbackBleed, appendix)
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
