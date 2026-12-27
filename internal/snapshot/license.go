package snapshot

import (
	"strings"

	licensepkg "sourcebound/internal/license"
)

func (job Job) CanDistribute(enforce bool) bool {
	return !enforce || job.License.AutoApproved() || (job.licenseReviewed && strings.TrimSpace(job.ReviewBasis) != "" && (!job.ReviewAtCostOnly || job.AtCost))
}

func (job Job) LicenseStatus() string {
	switch {
	case job.licenseReviewed && strings.TrimSpace(job.ReviewBasis) != "":
		return "reviewed"
	case job.License.AutoApproved():
		return licensepkg.LicenseAutoApproved
	case job.License.Status == "":
		return licensepkg.LicenseUnverified
	default:
		return job.License.Status
	}
}

func (job Job) LicenseMessage(enforce bool) string {
	if job.licenseReviewed && strings.TrimSpace(job.ReviewBasis) != "" {
		if job.ReviewAtCostOnly {
			return "Manually approved for supplier cost plus processing, with no book margin."
		}
		return "Manually approved for printing and distribution."
	}
	if job.License.AutoApproved() {
		return job.License.ID + " automatically approved. License and notices included in every volume."
	}

	switch job.License.Status {
	case licensepkg.LicenseCandidate:
		if enforce {
			return "An allowlisted license was detected. A review of the included files and printed notices is required before downloads or checkout."
		}
		return "An allowlisted license was detected. Review the included files and printed notices before selling copies."
	case licensepkg.LicenseMissing:
		return "No root license was identified at this commit. Confirm permission to reproduce and sell the included files."
	case licensepkg.LicenseReview:
		return "This commit has unfamiliar, mixed, or separately licensed material. Review the included files before distributing this edition."
	default:
		return "This snapshot has no saved license check. Take a new snapshot to check the license at its commit."
	}
}
