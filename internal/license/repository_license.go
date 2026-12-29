package license

import (
	"bytes"
	_ "embed"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/licensecheck"

	sourcepkg "sourcebound/internal/source"
)

const (
	LicenseUnverified   = "unverified"
	LicenseCandidate    = "candidate"
	LicenseAutoApproved = "auto_approved"
	LicenseMissing      = "missing"
	LicenseReview       = "review"
)

type licenseFileMatch struct {
	Path      string   `json:"path"`
	Unmatched []string `json:"unmatched,omitempty"`
	Percent   *float64 `json:"percent,omitempty"`
}

type LicenseAssessment struct {
	RootFiles       []licenseFileMatch `json:"root_files,omitempty"`
	Status          string             `json:"status,omitempty"`
	ID              string             `json:"id,omitempty"`
	Evidence        []string           `json:"evidence,omitempty"`
	ExactRootMatch  bool               `json:"exact_root_match,omitempty"`
	NoticesIncluded bool               `json:"notices_included,omitempty"`
}

const mitncID = "LicenseRef-MITNC-1.0"

// Upstream reference: the-shop/mitnc, commit c60939f.
//
//go:embed MITNC-1.0.txt
var mitncReference string

var mitncCopyright = regexp.MustCompile(`(?m)^Copyright \(c\) [0-9]{4} [^\r\n]+$`)
var mitncTerms = normalizeMITNC(mitncReference)

func normalizeMITNC(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	// Allow a project's attribution in the reference notice's position.
	if notice := mitncCopyright.FindStringIndex(text); notice != nil {
		text = text[:notice[0]] + "Copyright (c)" + text[notice[1]:]
	}
	return strings.Join(strings.Fields(text), " ")
}

func scanLicense(data []byte) licensecheck.Coverage {
	if bytes.Contains(data, []byte("MITNC-1.0")) && normalizeMITNC(string(data)) == mitncTerms {
		return licensecheck.Coverage{Percent: 100, Match: []licensecheck.Match{{ID: mitncID, End: len(data)}}}
	}
	return licensecheck.Scan(data)
}

var supportedPrintLicenses = map[string]bool{
	"AGPL-3.0":      true,
	"AGPL-3.0-only": true,
	"GPL-2.0":       true,
	"GPL-3.0":       true,
	"MIT":           true,
	mitncID:         true,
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

func (assessment LicenseAssessment) Distributable(reviewed bool, basis string, atCostOnly, atCost bool) bool {
	return assessment.AutoApproved() || (reviewed && strings.TrimSpace(basis) != "" && (!atCostOnly || atCost))
}

func (assessment LicenseAssessment) AutoApproved() bool {
	return assessment.Status == LicenseCandidate && assessment.ExactRootMatch &&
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

func LegalFile(name string) (license, notice bool) {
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
func UnmatchedLicenseText(data []byte, coverage licensecheck.Coverage) []string {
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

func AssessRepositoryLicense(archive, selected []sourcepkg.SourceFile) LicenseAssessment {
	result := LicenseAssessment{Status: LicenseMissing}
	kept := make(map[string]bool, len(selected))
	directories := sourcepkg.EditionDirectories(selected)
	for _, file := range selected {
		kept[file.Name] = true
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
		isLicense, notice := LegalFile(file.Name)
		dir := path.Dir(file.Name)
		if !directories[dir] || (!isLicense && !notice) {
			continue
		}
		if !isLicense {
			if dir == "." {
				rootNotice = true
				if !kept[file.Name] {
					review = true
					evidence("Notice omitted from the source listings: " + file.Name)
				}
			} else {
				// Free-form notices can include terms the license scanner cannot verify.
				review = true
				evidence("Separate notices require review: " + file.Name)
			}
			continue
		}

		licenseCounts[dir]++
		var id string
		var exact bool
		match := licenseFileMatch{Path: file.Name}
		if len(file.Data) <= 128<<10 {
			var percent float64
			coverage := scanLicense(file.Data)
			id, exact, percent = detectLicense(file.Data, coverage)
			match.Unmatched = UnmatchedLicenseText(file.Data, coverage)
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
			evidence("Unrecognized license text: " + file.Name)
		} else {
			evidence(file.Name + ": " + id)
		}
		if dir == "." {
			if !kept[file.Name] {
				review = true
				evidence("License omitted from this edition: " + file.Name)
			}
		} else if !exact || !supportedPrintLicenses[id] {
			review = true
			evidence("Nested license requires review: " + file.Name)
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
		isLicense, notice := LegalFile(file.Name)
		if isLicense || notice {
			continue
		}
		id := scopeLicenses["."]
		for dir := path.Dir(file.Name); dir != "."; dir = path.Dir(dir) {
			if scoped, ok := scopeLicenses[dir]; ok {
				id = scoped
				break
			}
		}
		for _, match := range spdxHeader.FindAllSubmatch(file.Data, -1) {
			value := strings.TrimSpace(string(bytes.TrimSuffix(bytes.TrimSpace(match[1]), []byte("*/"))))
			value = strings.TrimSpace(strings.TrimSuffix(value, "-->"))
			if !matchesSPDXLicense(id, value) {
				review = true
				evidence("Separate or mixed SPDX terms: " + file.Name + " (" + value + ")")
				break
			}
		}
	}
	if roots == 1 && supportedPrintLicenses[result.ID] && !review {
		result.Status = LicenseCandidate
	} else {
		result.Status = LicenseReview
	}
	return result
}
