package main

import (
	"path"
	"strings"
)

// Prefer a root README. Imported ZIPs can fall back to the shallowest README.
func readmeIndex(files []sourceFile, allowNested bool) int {
	first, best := -1, 0
	for i, file := range files {
		depth := strings.Count(file.name, "/")
		if depth > 0 && !allowNested {
			continue
		}
		name := strings.ToLower(path.Base(file.name))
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

func readmeFirst(files []sourceFile) []sourceFile {
	return promoteSourceFile(files, readmeIndex(files, false))
}

func bookFileOrder(files []sourceFile) []sourceFile {
	files = readmeFirst(files)
	return promoteSourceFile(files, rootLicenseIndex(files))
}

func rootLicenseIndex(files []sourceFile) int {
	for i, file := range files {
		if path.Dir(file.name) != "." {
			continue
		}
		if license, _ := legalFile(file.name); license {
			return i
		}
	}
	return -1
}

func promoteSourceFile(files []sourceFile, first int) []sourceFile {
	if first <= 0 {
		return files
	}
	ordered := make([]sourceFile, 0, len(files))
	ordered = append(ordered, files[first])
	ordered = append(ordered, files[:first]...)
	ordered = append(ordered, files[first+1:]...)
	return ordered
}
