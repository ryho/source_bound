package main

import (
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

type repositoryNoticeIndex struct {
	root        []string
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
	index := repositoryNoticeIndex{directories: make(map[string][]string), headers: make(map[string][]string)}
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
		if dir == "." {
			index.root = append(index.root, rows...)
		} else {
			index.directories[dir] = append(index.directories[dir], rows...)
		}
	}
	for _, file := range selected {
		license, notice := legalFile(file.name)
		if license || notice {
			continue
		}
		for line := range strings.SplitSeq(string(file.data), "\n") {
			line = strings.TrimSpace(line)
			if sourceNoticeLine.MatchString(line) {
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
	rowCount    int
}

func (index repositoryNoticeIndex) volume() volumeNotices {
	return volumeNotices{index: index, directories: make(map[string]bool), headers: make(map[string]bool), rowCount: len(index.root)}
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
		add(v.index.directories[dir])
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

func (index repositoryNoticeIndex) appendix(entries []bookEntry) [][]string {
	selection := index.volume()
	rows := append([]string(nil), index.root...)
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
