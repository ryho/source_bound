package book

import (
	"path"
	"strings"

	licensepkg "sourcebound/internal/license"
	sourcepkg "sourcebound/internal/source"
)

// Prefer a root README. Imported ZIPs can fall back to the shallowest README.
func readmeIndex(files []sourcepkg.SourceFile, allowNested bool) int {
	first, best := -1, 0
	for i, file := range files {
		depth := strings.Count(file.Name, "/")
		if depth > 0 && !allowNested {
			continue
		}
		name := strings.ToLower(path.Base(file.Name))
		if strings.TrimSuffix(name, path.Ext(name)) != "readme" && name != "readme" {
			continue
		}
		priority := 10
		switch name {
		case "readme.md":
			priority = 0
		case "readme":
			priority = 1
		case "readme.rst":
			priority = 2
		case "readme.txt":
			priority = 3
		}
		priority += depth * 20
		if first < 0 || priority < best {
			first, best = i, priority
		}
	}
	return first
}

func readmeFirst(files []sourcepkg.SourceFile) []sourcepkg.SourceFile {
	return promoteSourceFile(files, readmeIndex(files, false))
}

func bookFileOrder(files []sourcepkg.SourceFile) []sourcepkg.SourceFile {
	files = readmeFirst(files)
	return promoteSourceFile(files, rootLicenseIndex(files))
}

func rootLicenseIndex(files []sourcepkg.SourceFile) int {
	for i, file := range files {
		if path.Dir(file.Name) != "." {
			continue
		}
		if license, _ := licensepkg.LegalFile(file.Name); license {
			return i
		}
	}
	return -1
}

func promoteSourceFile(files []sourcepkg.SourceFile, first int) []sourcepkg.SourceFile {
	if first <= 0 {
		return files
	}
	ordered := make([]sourcepkg.SourceFile, 0, len(files))
	ordered = append(ordered, files[first])
	ordered = append(ordered, files[:first]...)
	ordered = append(ordered, files[first+1:]...)
	return ordered
}
