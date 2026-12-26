package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

type editionOptions struct {
	CoverColor string   `json:"coverColor,omitempty"`
	Mode       string   `json:"mode"`
	Include    []string `json:"include,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

const sourceEdition = "source"
const fullEdition = "full"

func (options *editionOptions) validate(project string) error {
	if options.CoverColor == "" {
		options.CoverColor = projectCoverColor(project)
	}
	if _, ok := coverColors[options.CoverColor]; !ok {
		return errors.New("unknown cover color")
	}
	if options.Mode == "" {
		options.Mode = sourceEdition
	}
	if options.Mode != sourceEdition && options.Mode != fullEdition {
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
	if options.Mode == fullEdition && len(seen) > 0 {
		return errors.New("path overrides apply to source editions")
	}
	return nil
}

var quotedBuildPath = regexp.MustCompile(`["']([A-Za-z0-9_./-]+)["']`)

func selectEditionFiles(files []sourceFile, options editionOptions) ([]sourceFile, []string, error) {
	var selected []sourceFile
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
		switch strings.ToLower(file.name) {
		case "setup.py", "setup.cfg", "pyproject.toml", "package.json", "cargo.toml", "cmakelists.txt", "makefile":
			for _, match := range quotedBuildPath.FindAllSubmatch(file.data, -1) {
				buildInputs[strings.TrimPrefix(string(match[1]), "./")] = true
			}
		}
	}
	total := 0
	for _, file := range files {
		var reason string
		if keep, specified := overrides[file.name]; specified {
			delete(overrides, file.name)
			if !keep {
				reason = "Excluded by request"
			}
		} else if options.Mode != fullEdition && !buildInputs[file.name] {
			reason = omissionReason(file)
		}
		if reason != "" {
			omitted = append(omitted, file.name+" — "+reason)
			continue
		}
		total += len(file.data)
		selected = append(selected, file)
	}
	if len(overrides) > 0 {
		return nil, omitted, errors.New("one or more override paths were not found as printable text files")
	}
	if total > maxRepositoryText {
		return nil, omitted, fmt.Errorf("The selected files contain %.2f MiB of printable text before page layout. The limit is %d MiB. Remove at least %d bytes of text by switching to Source Edition or listing files under Always exclude in the Source Edition settings.", float64(total)/(1<<20), maxRepositoryText>>20, total-maxRepositoryText)
	}
	if len(selected) == 0 {
		return nil, omitted, errors.New("the selected edition contains no printable files")
	}
	return selected, omitted, nil
}

func omissionReason(file sourceFile) string {
	name := strings.ToLower(file.name)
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
	if strings.HasPrefix(name, "generated-docs/") && bytes.Contains(file.data[:min(len(file.data), 512)], []byte("DO NOT EDIT")) {
		return "Generated documentation"
	}
	return ""
}
