package edition

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	coverpkg "sourcebound/internal/cover"
	sourcepkg "sourcebound/internal/source"
)

type EditionOptions struct {
	BookTitle    string   `json:"bookTitle,omitempty"`
	PendingTitle string   `json:"pendingTitle,omitempty"`
	CoverColor   string   `json:"coverColor,omitempty"`
	Mode         string   `json:"mode"`
	Include      []string `json:"include,omitempty"`
	Exclude      []string `json:"exclude,omitempty"`
}

const sourceEdition = "source"

const FullEdition = "full"

func (options *EditionOptions) Validate(project string) error {
	if options.BookTitle != "" {
		if !sourcepkg.IsZipSource(project) || !sourcepkg.ValidBookTitle(options.BookTitle) {
			return errors.New("ZIP book titles must contain 1–80 printable characters")
		}
	}
	if options.CoverColor == "" {
		options.CoverColor = coverpkg.ProjectCoverColor(project)
	}
	if _, ok := coverpkg.CoverColors[options.CoverColor]; !ok {
		return errors.New("unknown cover color")
	}
	if options.Mode == "" {
		options.Mode = sourceEdition
	}
	if options.Mode != sourceEdition && options.Mode != FullEdition {
		return errors.New("edition must be source or full")
	}
	seen := make(map[string]bool)
	for _, group := range [][]string{options.Include, options.Exclude} {
		for _, name := range group {
			if name == "." || !fs.ValidPath(name) || seen[name] || strings.ContainsAny(name, "\r\n\t") {
				return errors.New("overrides must use unique repository-relative file paths")
			}
			seen[name] = true
		}
	}
	if options.Mode == FullEdition && len(seen) > 0 {
		return errors.New("path overrides apply to source editions")
	}
	return nil
}

var quotedBuildPath = regexp.MustCompile(`["']([A-Za-z0-9_./-]+)["']`)

func SelectEditionFiles(files []sourcepkg.SourceFile, options EditionOptions) ([]sourcepkg.SourceFile, []string, error) {
	var selected []sourcepkg.SourceFile
	var omitted []string
	overrides := make(map[string]bool)
	for _, name := range options.Include {
		overrides[name] = true
	}
	for _, name := range options.Exclude {
		overrides[name] = false
	}
	buildInputs := make(map[string]bool)
	for _, file := range files {
		// Recognize exact local paths quoted in common root build manifests.
		switch strings.ToLower(file.Name) {
		case "setup.py", "setup.cfg", "pyproject.toml", "package.json", "cargo.toml", "cmakelists.txt", "makefile":
			for _, match := range quotedBuildPath.FindAllSubmatch(file.Data, -1) {
				buildInputs[strings.TrimPrefix(string(match[1]), "./")] = true
			}
		}
	}
	total := 0
	for _, file := range files {
		var reason string
		if keep, specified := overrides[file.Name]; specified {
			delete(overrides, file.Name)
			if !keep {
				reason = "Excluded by request"
			}
		} else if options.Mode != FullEdition && !buildInputs[file.Name] {
			reason = omissionReason(file)
		}
		if reason != "" {
			omitted = append(omitted, file.Name+" — "+reason)
			continue
		}
		total += len(file.Data)
		selected = append(selected, file)
	}
	if len(overrides) > 0 {
		return nil, omitted, errors.New("one or more override paths were not found as printable text files")
	}
	if total > sourcepkg.MaxRepositoryText {
		return nil, omitted, fmt.Errorf("The selected files contain %.2f MiB of printable text before page layout. The limit is %d MiB. Remove at least %d bytes of text by switching to Source Edition or listing files under Always exclude in the Source Edition settings.", float64(total)/(1<<20), sourcepkg.MaxRepositoryText>>20, total-sourcepkg.MaxRepositoryText)
	}
	if len(selected) == 0 {
		return nil, omitted, errors.New("the selected edition contains no printable files")
	}
	return selected, omitted, nil
}

func omissionReason(file sourcepkg.SourceFile) string {
	name := strings.ToLower(file.Name)
	base := path.Base(name)
	for _, part := range strings.Split(path.Dir(name), "/") {
		switch part {
		case "test", "tests", "__tests__", "testdata", "fixtures":
			return "Tests or fixtures"
		case "vendor", "node_modules", "third_party":
			return "Vendored dependency"
		}
	}
	switch {
	case name == base && strings.TrimSuffix(base, path.Ext(base)) == "changelog":
		return "Release history"
	case strings.HasPrefix(name, ".github/workflows/"), strings.HasPrefix(name, ".circleci/"), name == ".travis.yml":
		return "CI configuration"
	case strings.HasPrefix(name, "devscripts/"), strings.HasPrefix(name, ".github/"):
		return "Contributor tooling"
	case strings.HasPrefix(name, "dist/"), strings.HasPrefix(name, "build/"):
		return "Build output"
	case strings.HasPrefix(name, "docs/"):
		if strings.HasPrefix(base, "usage") || strings.HasPrefix(base, "install") ||
			strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "getting-started") {
			return ""
		}
		return "Supplementary documentation"
	case strings.HasSuffix(base, "_test.go"), strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"):
		return "Test file"
	}
	// Retain unfamiliar files, including runtime data and generated source
	// that may be imported without a literal manifest reference.
	if strings.HasPrefix(name, "generated-docs/") && bytes.Contains(file.Data[:min(len(file.Data), 512)], []byte("DO NOT EDIT")) {
		return "Generated documentation"
	}
	return ""
}
