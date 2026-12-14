package main

import (
	"path"
	"strings"
)

// Promote the root README before paginating so contents, file IDs, checksums and
// volume boundaries all describe the same order. Leave the caller's slice intact.
func readmeFirst(files []sourceFile) []sourceFile {
	first, best := -1, 100
	for i, file := range files {
		if strings.Contains(file.name, "/") {
			continue
		}
		name := strings.ToLower(file.name)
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
		if priority < best {
			first, best = i, priority
		}
	}
	if first <= 0 {
		return files
	}
	ordered := make([]sourceFile, 0, len(files))
	ordered = append(ordered, files[first])
	ordered = append(ordered, files[:first]...)
	ordered = append(ordered, files[first+1:]...)
	return ordered
}
