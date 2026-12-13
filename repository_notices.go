package main

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

const (
	noticeRows  = 48
	noticeWidth = 86
)

var sourceNoticeLine = regexp.MustCompile(`(?i)^[ \t]*(?:(?://+|#+|/\*+|\*+|<!--|;+|--+)\s*)?(?:SPDX-License-Identifier:|SPDX-FileCopyrightText:|Copyright\b|©)`)

func editionDirectories(files []sourceFile) map[string]bool {
	directories := map[string]bool{".": true}
	for _, file := range files {
		for dir := path.Dir(file.name); dir != "." && !directories[dir]; dir = path.Dir(dir) {
			directories[dir] = true
		}
	}
	return directories
}

// Include standalone legal files that apply to the edition, even if the reader
// omitted their source listings. Preserve common file-level notices as well,
// since a source file may be split between independently sold volumes.
func repositoryNotices(archive, selected []sourceFile) ([][]string, error) {
	directories := editionDirectories(selected)
	var pages [][]string
	var rows []string
	appendLine := func(line string) {
		line = strings.ReplaceAll(strings.TrimSuffix(line, "\r"), "\t", "    ")
		text := []rune(line)
		for len(text) > noticeWidth {
			rows = append(rows, string(text[:noticeWidth]))
			if len(rows) == noticeRows {
				pages, rows = append(pages, rows), nil
			}
			text = text[noticeWidth:]
		}
		rows = append(rows, string(text))
		if len(rows) == noticeRows {
			pages, rows = append(pages, rows), nil
		}
	}
	for _, file := range archive {
		license, notice := legalFile(file.name)
		if (!license && !notice) || !directories[path.Dir(file.name)] {
			continue
		}
		appendLine(file.name)
		for line := range strings.SplitSeq(string(file.data), "\n") {
			if len(pages) >= maxPaperbackPages-bookFrontPages(1) {
				return nil, errors.New("license notices leave no room for source pages in a paperback volume")
			}
			appendLine(line)
		}
		appendLine("")
	}
	seen := make(map[string]bool)
	hasHeaders := false
	for _, file := range selected {
		license, notice := legalFile(file.name)
		if license || notice {
			continue
		}
		for line := range strings.SplitSeq(string(file.data), "\n") {
			line = strings.TrimSpace(line)
			if !sourceNoticeLine.MatchString(line) || seen[line] {
				continue
			}
			seen[line] = true
			if !hasHeaders {
				appendLine("Notices reproduced from the included source files")
				hasHeaders = true
			}
			appendLine(line)
			if len(pages) >= maxPaperbackPages-bookFrontPages(1) {
				return nil, errors.New("license notices leave no room for source pages in a paperback volume")
			}
		}
	}
	if len(rows) > 0 {
		pages = append(pages, rows)
	}
	if len(pages) >= maxPaperbackPages-bookFrontPages(1) {
		return nil, errors.New("license notices leave no room for source pages in a paperback volume")
	}
	return pages, nil
}
