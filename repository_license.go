package main

import (
	"bytes"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/licensecheck"
)

const (
	licenseUnverified   = "unverified"
	licenseCandidate    = "candidate"
	licenseAutoApproved = "auto_approved"
	licenseMissing      = "missing"
	licenseReview       = "review"
)

type licenseFileMatch struct {
	Path      string   `json:"path"`
	Unmatched []string `json:"unmatched,omitempty"`
	Percent   *float64 `json:"percent,omitempty"`
}

type licenseAssessment struct {
	RootFiles       []licenseFileMatch `json:"root_files,omitempty"`
	Status          string             `json:"status,omitempty"`
	ID              string             `json:"id,omitempty"`
	Evidence        []string           `json:"evidence,omitempty"`
	ExactRootMatch  bool               `json:"exact_root_match,omitempty"`
	NoticesIncluded bool               `json:"notices_included,omitempty"`
}

var supportedPrintLicenses = map[string]bool{
	"AGPL-3.0":      true,
	"AGPL-3.0-only": true,
	"GPL-2.0":       true,
	"GPL-3.0":       true,
	"MIT":           true,
	"BSD-2-Clause":  true,
	"BSD-3-Clause":  true,
	"BSD-4-Clause":  true,
	"Apache-2.0":    true,
	"ISC":           true,
	"MIT-0":         true,
	"Zlib":          true,
	"PostgreSQL":    true,
	"Python-2.0":    true,
	"Artistic-2.0":  true,
	"CC0-1.0":       true,
	"Unlicense":     true,
	"0BSD":          true,
}

func (assessment licenseAssessment) autoApproved() bool {
	return assessment.Status == licenseCandidate && assessment.ExactRootMatch &&
		assessment.NoticesIncluded && supportedPrintLicenses[assessment.ID]
}

func matchesSPDXLicense(id, declaration string) bool {
	if id == "" {
		return false
	}
	if declaration == id {
		return true
	}
	// Full GNU license texts use the base ID in licensecheck. File headers
	// can use a single SPDX version qualifier for the same version.
	switch id {
	case "GPL-2.0", "GPL-3.0", "AGPL-3.0":
		return declaration == id+"-only" || declaration == id+"-or-later" || declaration == id+"+"
	}
	return false
}

var spdxHeader = regexp.MustCompile(`(?im)SPDX-License-Identifier:[ \t]*([^\r\n]+)`)

func legalFile(name string) (license, notice bool) {
	base := strings.ToLower(path.Base(name))
	for _, prefix := range []string{"license-", "license_", "licence-", "copying-", "copying_"} {
		if strings.HasPrefix(base, prefix) {
			return true, false
		}
	}
	stem, _, _ := strings.Cut(base, ".")
	// GCC and other GNU projects use versioned names such as COPYING3.LIB.
	if version, ok := strings.CutPrefix(stem, "copying"); ok && version != "" &&
		strings.Trim(version, "0123456789") == "" {
		return true, false
	}
	switch stem {
	case "license", "licence", "copying", "unlicense":
		return true, false
	case "notice", "notices", "copyright", "third-party-notices", "third_party_notices", "third-party-licenses", "third_party_licenses":
		return false, true
	}
	return false, false
}

func detectLicense(data []byte, coverage licensecheck.Coverage) (string, bool, float64) {
	var id string
	for _, match := range coverage.Match {
		if match.IsURL {
			continue
		}
		if id != "" && id != match.ID {
			return "", false, coverage.Percent
		}
		id = match.ID
	}
	if coverage.Percent < 90 {
		return "", false, coverage.Percent
	}
	if coverage.Percent == 100 {
		return id, true, coverage.Percent
	}
	// A standalone heading may be outside the scanner match. Require the
	// rest of the file to match the same license in full.
	heading, body, ok := bytes.Cut(bytes.TrimSpace(data), []byte{'\n'})
	if ok && isLicenseHeading(id, string(heading)) {
		bodyMatch := licensecheck.Scan(bytes.TrimSpace(body))
		return id, bodyMatch.Percent == 100 && len(bodyMatch.Match) == 1 &&
			bodyMatch.Match[0].ID == id && !bodyMatch.Match[0].IsURL, coverage.Percent
	}
	return id, false, coverage.Percent
}

var licenseHeadings = map[string][]string{
	"MIT":           {"mit license"},
	"MIT-0":         {"mit no attribution", "mit no attribution license"},
	"BSD-2-Clause":  {"bsd 2 clause license", "simplified bsd license"},
	"BSD-3-Clause":  {"bsd 3 clause license", "new bsd license"},
	"BSD-4-Clause":  {"bsd 4 clause license", "original bsd license"},
	"Apache-2.0":    {"apache license version 2 0", "apache license 2 0"},
	"ISC":           {"isc license"},
	"Zlib":          {"zlib license"},
	"PostgreSQL":    {"postgresql license"},
	"Python-2.0":    {"python license 2 0", "python software foundation license version 2"},
	"Artistic-2.0":  {"artistic license 2 0", "artistic license version 2 0"},
	"CC0-1.0":       {"cc0 1 0 universal"},
	"0BSD":          {"bsd zero clause license", "zero clause bsd license"},
	"AGPL-3.0":      {"gnu affero general public license", "gnu affero general public license version 3"},
	"AGPL-3.0-only": {"gnu affero general public license", "gnu affero general public license version 3"},
}

func isLicenseHeading(id, heading string) bool {
	if !supportedPrintLicenses[id] {
		return false
	}
	normalize := func(text string) string {
		words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
		return strings.TrimPrefix(strings.Join(words, " "), "the ")
	}
	title := normalize(heading)
	if title == normalize(id) {
		return true
	}
	for _, allowed := range licenseHeadings[id] {
		if title == allowed {
			return true
		}
	}
	return false
}

// Keep short excerpts of the original text outside the scanner's matches.
func unmatchedLicenseText(data []byte, coverage licensecheck.Coverage) []string {
	if coverage.Percent == 100 {
		return nil
	}
	matches := append([]licensecheck.Match(nil), coverage.Match...)
	sort.Slice(matches, func(i, j int) bool { return matches[i].Start < matches[j].Start })
	const maxExcerpts, maxBytes = 3, 400
	var excerpts []string
	add := func(gap []byte) {
		gap = bytes.TrimSpace(gap)
		if len(gap) == 0 || len(excerpts) == maxExcerpts {
			return
		}
		if len(gap) <= maxBytes {
			excerpts = append(excerpts, string(gap))
			return
		}
		end := maxBytes
		for !utf8.RuneStart(gap[end]) {
			end--
		}
		excerpts = append(excerpts, string(gap[:end])+"…")
	}
	end := 0
	for _, match := range matches {
		if match.Start > end {
			add(data[end:match.Start])
		}
		end = max(end, match.End)
	}
	add(data[end:])
	return excerpts
}

func assessRepositoryLicense(archive, selected []sourceFile) licenseAssessment {
	result := licenseAssessment{Status: licenseMissing}
	kept := make(map[string]bool, len(selected))
	directories := editionDirectories(selected)
	for _, file := range selected {
		kept[file.name] = true
	}
	scopeLicenses := make(map[string]string)
	licenseCounts := make(map[string]int)
	review, rootNotice := false, false
	evidence := func(reason string) {
		// Keep snapshot metadata and the review UI bounded for large repositories.
		if len(result.Evidence) < 12 {
			result.Evidence = append(result.Evidence, reason)
		}
	}
	for _, file := range archive {
		isLicense, notice := legalFile(file.name)
		dir := path.Dir(file.name)
		if !directories[dir] || (!isLicense && !notice) {
			continue
		}
		if !isLicense {
			if dir == "." {
				rootNotice = true
				if !kept[file.name] {
					review = true
					evidence("Notice omitted from the source listings: " + file.name)
				}
			} else {
				// Free-form notices can include terms the license scanner cannot verify.
				review = true
				evidence("Separate notices require review: " + file.name)
			}
			continue
		}

		licenseCounts[dir]++
		var id string
		var exact bool
		match := licenseFileMatch{Path: file.name}
		if len(file.data) <= 128<<10 {
			var percent float64
			coverage := licensecheck.Scan(file.data)
			id, exact, percent = detectLicense(file.data, coverage)
			match.Unmatched = unmatchedLicenseText(file.data, coverage)
			match.Percent = &percent
		}
		if len(result.RootFiles) < 11 || (dir == "." && len(result.RootFiles) < 12) {
			result.RootFiles = append(result.RootFiles, match)
		}
		if licenseCounts[dir] == 1 {
			scopeLicenses[dir] = id
			if dir == "." {
				result.ID, result.ExactRootMatch = id, exact
			}
		} else if dir != "." {
			review = true
			evidence("More than one license file applies in " + dir)
		}
		if id == "" {
			evidence("Unrecognized license text: " + file.name)
		} else {
			evidence(file.name + ": " + id)
		}
		if dir == "." {
			if !kept[file.name] {
				review = true
				evidence("License omitted from this edition: " + file.name)
			}
		} else if !exact || !supportedPrintLicenses[id] {
			review = true
			evidence("Nested license requires review: " + file.name)
		}
	}
	roots := licenseCounts["."]
	if roots == 0 {
		evidence("No recognizable root license file was available in this commit.")
		return result
	}
	if rootNotice {
		result.ExactRootMatch = false
	}
	if roots > 1 {
		result.ID = ""
		evidence("More than one root license file was found.")
	}
	for _, file := range selected {
		isLicense, notice := legalFile(file.name)
		if isLicense || notice {
			continue
		}
		id := scopeLicenses["."]
		for dir := path.Dir(file.name); dir != "."; dir = path.Dir(dir) {
			if scoped, ok := scopeLicenses[dir]; ok {
				id = scoped
				break
			}
		}
		for _, match := range spdxHeader.FindAllSubmatch(file.data, -1) {
			value := strings.TrimSpace(string(bytes.TrimSuffix(bytes.TrimSpace(match[1]), []byte("*/"))))
			value = strings.TrimSpace(strings.TrimSuffix(value, "-->"))
			if !matchesSPDXLicense(id, value) {
				review = true
				evidence("Separate or mixed SPDX terms: " + file.name + " (" + value + ")")
				break
			}
		}
	}
	if roots == 1 && supportedPrintLicenses[result.ID] && !review {
		result.Status = licenseCandidate
	} else {
		result.Status = licenseReview
	}
	return result
}

func (job repositoryJob) canDistribute(enforce bool) bool {
	return !enforce || job.license.autoApproved() || (job.licenseReviewed && strings.TrimSpace(job.reviewBasis) != "" && (!job.reviewAtCostOnly || job.atCost))
}

func (job repositoryJob) licenseStatus() string {
	switch {
	case job.licenseReviewed && strings.TrimSpace(job.reviewBasis) != "":
		return "reviewed"
	case job.license.autoApproved():
		return licenseAutoApproved
	case job.license.Status == "":
		return licenseUnverified
	default:
		return job.license.Status
	}
}

func (job repositoryJob) licenseMessage(enforce bool) string {
	if job.licenseReviewed && strings.TrimSpace(job.reviewBasis) != "" {
		if job.reviewAtCostOnly {
			return "Manually approved for supplier cost plus processing, with no book margin."
		}
		return "Manually approved for printing and distribution."
	}
	if job.license.autoApproved() {
		return job.license.ID + " automatically approved. License and notices included in every volume."
	}

	switch job.license.Status {
	case licenseCandidate:
		if enforce {
			return "An allowlisted license was detected. A review of the included files and printed notices is required before downloads or checkout."
		}
		return "An allowlisted license was detected. Review the included files and printed notices before selling copies."
	case licenseMissing:
		return "No root license was identified at this commit. Confirm permission to reproduce and sell the included files."
	case licenseReview:
		return "This commit has unfamiliar, mixed, or separately licensed material. Review the included files before distributing this edition."
	default:
		return "This snapshot has no saved license check. Take a new snapshot to check the license at its commit."
	}
}
