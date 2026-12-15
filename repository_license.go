package main

import (
	"bytes"
	"path"
	"regexp"
	"sort"
	"strings"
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

var allowedPrintLicenses = map[string]bool{
	"AGPL-3.0": true, "AGPL-3.0-only": true,
	"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true,
	"BSD-4-Clause": true, "Apache-2.0": true, "ISC": true,
	"MIT-0": true, "Zlib": true, "PostgreSQL": true,
	"Python-2.0": true, "Artistic-2.0": true, "CC0-1.0": true,
	"Unlicense": true, "0BSD": true,
}

var autoApprovedPrintLicenses = map[string]bool{
	"AGPL-3.0": true, "AGPL-3.0-only": true,
	"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true,
	"Unlicense": true, "0BSD": true, "MIT-0": true, "ISC": true,
	"Zlib": true, "CC0-1.0": true,
}

func (assessment licenseAssessment) autoApproved() bool {
	return assessment.Status == licenseCandidate && assessment.ExactRootMatch &&
		assessment.NoticesIncluded && autoApprovedPrintLicenses[assessment.ID]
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
	// Some MIT files use a parenthesized title that the scanner leaves unmatched.
	// Ignore only that standalone first line for matching, not for printed notices.
	heading, body, ok := bytes.Cut(bytes.TrimSpace(data), []byte{'\n'})
	if id == "MIT" && ok && bytes.EqualFold(bytes.TrimSpace(heading), []byte("(The MIT License)")) {
		bodyMatch := licensecheck.Scan(bytes.TrimSpace(body))
		return id, bodyMatch.Percent == 100 && len(bodyMatch.Match) == 1 &&
			bodyMatch.Match[0].ID == "MIT" && !bodyMatch.Match[0].IsURL, coverage.Percent
	}
	return id, false, coverage.Percent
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
	var roots int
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
		if isLicense && dir == "." {
			roots++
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
			if len(result.RootFiles) < 12 {
				result.RootFiles = append(result.RootFiles, match)
			}
			if roots == 1 {
				result.ID, result.ExactRootMatch = id, exact
			}
			if id == "" {
				evidence("Unrecognized license text: " + file.name)
			} else {
				evidence(file.name + ": " + id)
			}
			if !kept[file.name] {
				review = true
				evidence("License omitted from this edition: " + file.name)
			}
			continue
		}
		if (isLicense || notice) && dir != "." {
			if directories[dir] {
				review = true
				evidence("Separate licensing or notices for included files: " + file.name)
			}
		} else if notice {
			rootNotice = true
			if !kept[file.name] {
				review = true
				evidence("Notice omitted from the source listings: " + file.name)
			}
		}

	}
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
		for _, match := range spdxHeader.FindAllSubmatch(file.data, -1) {
			value := strings.TrimSpace(string(bytes.TrimSuffix(bytes.TrimSpace(match[1]), []byte("*/"))))
			value = strings.TrimSpace(strings.TrimSuffix(value, "-->"))
			// The scanner uses the legacy SPDX identifier for a standard AGPL v3 file.
			if value == "AGPL-3.0-only" && result.ID == "AGPL-3.0" {
				continue
			}
			if result.ID == "" || value != result.ID {
				review = true
				evidence("Separate or mixed SPDX terms: " + file.name)
				break
			}
		}
	}
	if roots == 1 && allowedPrintLicenses[result.ID] && !review {
		result.Status = licenseCandidate
	} else {
		result.Status = licenseReview
	}
	return result
}

func (job repositoryJob) canDistribute(enforce bool) bool {
	return !enforce || job.license.autoApproved() || (job.licenseReviewed && (job.license.Status == licenseCandidate || job.reviewBasis != "") && (!job.reviewAtCostOnly || job.atCost))
}

func (job repositoryJob) licenseStatus() string {
	switch {
	case job.licenseReviewed:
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
	if job.licenseReviewed && job.reviewBasis != "" {
		if job.reviewAtCostOnly {
			return "Manually approved for supplier cost plus processing, with no book margin."
		}
		return "Manually approved for printing and distribution."
	}
	if job.license.autoApproved() && !job.licenseReviewed {
		return "Automatically approved under the SourceBound license policy. Every volume includes a license and notices appendix."
	}

	switch job.license.Status {
	case licenseCandidate:
		if job.licenseReviewed {
			return "This edition was reviewed for printing."
		}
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
