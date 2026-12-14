package main

import "context"

const (
	minPaperbackPages = 32
	maxPaperbackPages = 800
)

type repositoryVolume struct {
	pdf                       []byte
	pages                     int
	printInterior, printCover []byte
	printPages                int
}

type volumeLayout struct {
	pages    []sourcePage
	contents []bookEntry
}

func bookFrontPages(entries int) int {
	return 3 + (entries+bookTOCRows-1)/bookTOCRows
}

func planRepositoryVolumes(pages []sourcePage, contents []bookEntry, appendixPages int) []volumeLayout {
	limit := maxPaperbackPages - appendixPages
	if len(pages)+bookFrontPages(len(contents)) <= limit {
		return []volumeLayout{{pages: pages, contents: contents}}
	}
	var volumes []volumeLayout
	start, file := 0, 0
	for start < len(pages) {
		end := start
		var entries []bookEntry
		for file < len(contents) {
			entry := contents[file]
			fileEnd := entry.start + entry.pages
			remaining := fileEnd - end
			available := limit - bookFrontPages(len(entries)+1) - (end - start)
			if available <= 0 {
				break
			}
			// Move a file to the next volume if it fits there in full.
			if len(entries) > 0 && remaining > available && remaining <= limit-bookFrontPages(1) {
				break
			}
			entry.start = end - start
			entry.pages = min(remaining, available)
			entries = append(entries, entry)
			end += entry.pages
			if end < fileEnd {
				break
			}
			file++
		}
		volumes = append(volumes, volumeLayout{pages: pages[start:end], contents: entries})
		start = end
	}
	return volumes
}

func renderRepositoryVolumes(ctx context.Context, files []sourceFile, edition *repositoryEdition, appendix [][]string) ([]repositoryVolume, error) {
	pages, contents, err := paginateFiles(files, true)
	if err != nil {
		return nil, err
	}
	layouts := planRepositoryVolumes(pages, contents, len(appendix))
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
		pageCount := len(layout.pages) + bookFrontPages(len(layout.contents)) + len(appendix)
		padding := 0
		if len(layouts) > 1 {
			padding = max(0, minPaperbackPages-pageCount)
		}
		pdf, err := renderPages(layout.pages, layout.contents, &volumeEdition, i+1, len(layouts), padding, 0, appendix)
		if err != nil {
			return nil, err
		}
		volume := repositoryVolume{pdf: pdf, pages: pageCount + padding}
		// Keep the download at trim size and prepare separate files for printing.
		volume.printPages = (max(minPaperbackPages, volume.pages) + 3) / 4 * 4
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
