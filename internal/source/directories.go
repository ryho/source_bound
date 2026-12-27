package source

import (
	"path"
)

func EditionDirectories(files []SourceFile) map[string]bool {
	directories := map[string]bool{".": true}
	for _, file := range files {
		for dir := path.Dir(file.Name); dir != "." && !directories[dir]; dir = path.Dir(dir) {
			directories[dir] = true
		}
	}
	return directories
}
