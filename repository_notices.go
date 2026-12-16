package main

import (
	"html"
	"path"
	"regexp"
	"strings"
)

const (
	noticeRows  = 48
	noticeWidth = 86
)

var sourceNoticeLine = regexp.MustCompile(`(?i)^[ \t]*(?:(?://+|#+|/\*+|\*+|<!--|;+|--+)\s*)?(?:SPDX-License-Identifier:|SPDX-FileCopyrightText:|Copyright\b|©)`)

var noticeComment = regexp.MustCompile(`^(?://+|#+|/\*+|\*+|<!--|;+|--+)\s*`)
var copyrightPrefix = regexp.MustCompile(`(?i)^(?:SPDX-FileCopyrightText:\s*)?(?:copyright\b\s*)?(?:©|\(c\))\s*|(?i)^(?:SPDX-FileCopyrightText:\s*(?:copyright\b\s*)?|copyright\b\s*)`)

func normalizedNotice(line string) string {
	line = strings.TrimSpace(html.UnescapeString(line))
	line = noticeComment.ReplaceAllString(line, "")
	line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(line, "*/"), "-->"))
	if !sourceNoticeLine.MatchString(line) && !copyrightPrefix.MatchString(line) {
		return ""
	}
	line = copyrightPrefix.ReplaceAllString(line, "Copyright ")
	// Markdown sometimes puts the address in parentheses around an autolink.
	line = strings.ReplaceAll(strings.ReplaceAll(line, "(<", "<"), ">)", ">")
	return strings.Join(strings.Fields(line), " ")
}

func editionDirectories(files []sourceFile) map[string]bool {
	directories := map[string]bool{".": true}
	for _, file := range files {
		for dir := path.Dir(file.name); dir != "." && !directories[dir]; dir = path.Dir(dir) {
			directories[dir] = true
		}
	}
	return directories
}

type repositoryNoticeIndex struct {
	root        []string
	files       map[string][]string
	directories map[string][]string
	headers     map[string][]string
}

func wrapNoticeLine(line string) []string {
	text := []rune(strings.ReplaceAll(strings.TrimSuffix(line, "\r"), "\t", "    "))
	var rows []string
	for len(text) > noticeWidth {
		rows = append(rows, string(text[:noticeWidth]))
		text = text[noticeWidth:]
	}
	return append(rows, string(text))
}

func repositoryNotices(archive, selected []sourceFile) repositoryNoticeIndex {
	index := repositoryNoticeIndex{files: make(map[string][]string), directories: make(map[string][]string), headers: make(map[string][]string)}
	directories := editionDirectories(selected)
	for _, file := range archive {
		license, notice := legalFile(file.name)
		dir := path.Dir(file.name)
		if (!license && !notice) || !directories[dir] {
			continue
		}
		rows := wrapNoticeLine(file.name)
		for line := range strings.SplitSeq(string(file.data), "\n") {
			rows = append(rows, wrapNoticeLine(line)...)
		}
		rows = append(rows, "")
		index.files[file.name] = rows
		index.directories[dir] = append(index.directories[dir], file.name)
	}
	for _, file := range selected {
		license, notice := legalFile(file.name)
		if license || notice {
			continue
		}
		for line := range strings.SplitSeq(string(file.data), "\n") {
			line = normalizedNotice(line)
			if line != "" {
				index.headers[file.name] = append(index.headers[file.name], line)
			}
		}
	}
	return index
}

type volumeNotices struct {
	index       repositoryNoticeIndex
	directories map[string]bool
	headers     map[string]bool
	complete    map[string]bool
	rowCount    int
}

func (index repositoryNoticeIndex) volume() volumeNotices {
	rowCount := len(index.root)
	for _, name := range index.directories["."] {
		rowCount += len(index.files[name])
	}
	return volumeNotices{index: index, directories: make(map[string]bool), headers: make(map[string]bool), rowCount: rowCount}
}

func (v *volumeNotices) addFile(name string, emit func([]string)) {
	add := func(rows []string) {
		v.rowCount += len(rows)
		if emit != nil {
			emit(rows)
		}
	}
	for dir := path.Dir(name); dir != "." && !v.directories[dir]; dir = path.Dir(dir) {
		v.directories[dir] = true
		for _, file := range v.index.directories[dir] {
			if !v.complete[file] {
				add(v.index.files[file])
			}
		}
	}
	for _, header := range v.index.headers[name] {
		if v.headers[header] {
			continue
		}
		if len(v.headers) == 0 {
			add([]string{"Notices reproduced from the included source files"})
		}
		v.headers[header] = true
		add(wrapNoticeLine(header))
	}
}

func (v volumeNotices) pages() int {
	return (v.rowCount + noticeRows - 1) / noticeRows
}

func (index repositoryNoticeIndex) appendix(entries []bookEntry, source ...[]sourcePage) [][]string {
	selection := index.volume()
	rows := append([]string(nil), index.root...)
	if len(source) > 0 {
		selection.complete = make(map[string]bool)
		for _, entry := range entries {
			if _, legal := index.files[entry.path]; legal && entry.pages > 0 {
				first := source[0][entry.start]
				selection.complete[entry.path] = first.part == 1 && entry.pages == first.parts
			}
		}
	}
	for _, name := range index.directories["."] {
		if !selection.complete[name] {
			rows = append(rows, index.files[name]...)
		}
	}
	for _, entry := range entries {
		selection.addFile(entry.path, func(lines []string) { rows = append(rows, lines...) })
	}
	var pages [][]string
	for len(rows) > 0 {
		n := min(noticeRows, len(rows))
		pages = append(pages, rows[:n])
		rows = rows[n:]
	}
	return pages
}

func (index repositoryNoticeIndex) hasContent() bool {
	return len(index.root) > 0 || len(index.files) > 0 || len(index.directories) > 0 || len(index.headers) > 0
}
