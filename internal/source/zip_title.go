package source

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

func ValidBookTitle(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 80 && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func ZipBookTitle(archive string, files []SourceFile) string {
	var metadata string
	root := ""
	if len(files) > 0 {
		if dir, _, ok := strings.Cut(files[0].Name, "/"); ok {
			root = dir + "/"
			for _, file := range files {
				if !strings.HasPrefix(file.Name, root) {
					root = ""
					break
				}
			}
		}
	}
	for _, file := range files {
		switch strings.ToLower(strings.TrimPrefix(file.Name, root)) {
		case "readme.md", "readme.markdown", "readme", "readme.txt":
			for _, line := range strings.Split(string(file.Data), "\n") {
				line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
				if heading, ok := strings.CutPrefix(line, "# "); ok {
					heading = strings.TrimSpace(strings.Trim(heading, "#"))
					if ValidBookTitle(heading) {
						return heading
					}
				}
			}
		case "package.json", "composer.json":
			var pkg struct{ Name string }
			if json.Unmarshal(file.Data, &pkg) == nil && ValidBookTitle(pkg.Name) {
				metadata = path.Base(pkg.Name)
			}
		}
	}
	if metadata != "" {
		return readableTitle(metadata)
	}
	u, _ := url.Parse(archive)
	name := path.Base(u.Path)
	return readableTitle(strings.TrimSuffix(name, path.Ext(name)))
}

func readableTitle(name string) string {
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(name))
	for i, word := range words {
		if word == strings.ToLower(word) {
			letters := []rune(word)
			if len(letters) > 1 && letters[0] == 'v' && unicode.IsDigit(letters[1]) {
				continue
			}
			letters[0] = unicode.ToUpper(letters[0])
			words[i] = string(letters)
		}
	}
	title := strings.Join(words, " ")
	if ValidBookTitle(title) {
		return title
	}
	return "Source archive"
}
