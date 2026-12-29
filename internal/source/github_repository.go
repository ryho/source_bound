package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxGitHubArchiveBytes      = 64 << 20
	maxArchiveExpanded         = 128 << 20
	MaxRepositoryText          = 25 << 20
	MaxRepositoryPages         = 32768
	githubArchiveExpandedError = "This GitHub repository archive exceeds the %d MiB limit after decompression. This limit applies before SourceBound selects files for the book, so changing edition settings won't reduce the archive size. Try a smaller repository or import a ZIP containing only the files you want to print."
)

var (
	errGitHubArchiveTooLarge = fmt.Errorf("The compressed GitHub archive exceeds the %d MiB download limit. Try a smaller repository or import a ZIP containing only the files you want to print.", maxGitHubArchiveBytes>>20)
	githubOwner              = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	githubRepo               = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	GithubSHA                = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
)

type RepositoryEdition struct {
	Description  *string
	BookTitle    string
	CoverColor   string
	Repository   string
	Branch       string
	Sha          string
	Committed    time.Time
	Generated    time.Time
	Mode         string
	RepeatReadme bool
}

func GithubRepositorySlug(rawURL string) (string, error) {
	link, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && strings.EqualFold(link.Host, "github.com") && link.User == nil &&
		(link.Scheme == "https" || link.Scheme == "http") {
		repository := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(link.Path, "/"), "/"), ".git")
		owner, repo, ok := strings.Cut(repository, "/")
		if ok && githubOwner.MatchString(owner) && githubRepo.MatchString(repo) && repo != "." && repo != ".." {
			return owner + "/" + repo, nil
		}
	}
	return "", errors.New("enter a GitHub repository URL like https://github.com/owner/repo")
}

func GithubArchiveClient() *http.Client {
	return &http.Client{
		Timeout: 45 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 || request.URL.Scheme != "https" || request.URL.User != nil ||
				(request.URL.Host != "api.github.com" && request.URL.Host != "codeload.github.com") {
				return errors.New("GitHub returned an unexpected archive redirect")
			}
			return nil
		},
	}
}

func getGitHub(ctx context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "Source Bound")
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("could not reach GitHub")
	}
	if response.StatusCode == http.StatusOK {
		return response, nil
	}
	response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return nil, errors.New("GitHub repository or commit not found or unavailable without authentication")
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, errors.New("GitHub denied the request or rate-limited the server. Try again later")
	case http.StatusConflict:
		return nil, errors.New("GitHub repository has no commits")
	default:
		return nil, fmt.Errorf("GitHub request returned HTTP %d", response.StatusCode)
	}
}

func ReadGitHubJSON(ctx context.Context, client *http.Client, endpoint string, result any) error {
	response, err := getGitHub(ctx, client, endpoint)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(result); err != nil {
		return errors.New("could not read GitHub repository metadata")
	}
	return nil
}

func ResolveRepositoryEdition(ctx context.Context, client *http.Client, slug string) (RepositoryEdition, error) {
	var repo struct {
		Description   string
		DefaultBranch string `json:"default_branch"`
	}
	if err := ReadGitHubJSON(ctx, client, slug, &repo); err != nil {
		return RepositoryEdition{}, err
	}
	if repo.DefaultBranch == "" {
		return RepositoryEdition{}, errors.New("GitHub did not report a default branch")
	}
	query := url.Values{"sha": {repo.DefaultBranch}, "per_page": {"1"}}
	var commits []struct {
		SHA    string
		Commit struct {
			Committer struct{ Date time.Time }
		}
	}
	if err := ReadGitHubJSON(ctx, client, slug+"/commits?"+query.Encode(), &commits); err != nil {
		return RepositoryEdition{}, err
	}
	if len(commits) == 0 || !GithubSHA.MatchString(commits[0].SHA) || commits[0].Commit.Committer.Date.IsZero() {
		return RepositoryEdition{}, errors.New("GitHub did not report a commit and commit date for the default branch")
	}
	return RepositoryEdition{
		Repository: slug, Description: &repo.Description, Branch: repo.DefaultBranch, Sha: commits[0].SHA, Committed: commits[0].Commit.Committer.Date.UTC(),
	}, nil
}

func FetchRepository(ctx context.Context, client *http.Client, edition RepositoryEdition) ([]SourceFile, int, error) {
	response, err := getGitHub(ctx, client, edition.Repository+"/tarball/"+edition.Sha)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	if response.ContentLength > maxGitHubArchiveBytes {
		return nil, 0, errGitHubArchiveTooLarge
	}
	return readRepositoryArchive(response.Body)
}

func readRepositoryArchive(body io.Reader) ([]SourceFile, int, error) {
	compressed := &io.LimitedReader{R: body, N: maxGitHubArchiveBytes + 1}
	return readLimitedRepositoryArchive(compressed)
}

func readLimitedRepositoryArchive(compressed *io.LimitedReader) ([]SourceFile, int, error) {
	// A streaming download can hit the limit in the middle of a tar entry.
	files, skipped, err := parseRepositoryArchive(compressed)
	if compressed.N == 0 {
		return nil, 0, errGitHubArchiveTooLarge
	}
	return files, skipped, err
}

func parseRepositoryArchive(compressed io.Reader) ([]SourceFile, int, error) {
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return nil, 0, errors.New("could not open the GitHub archive")
	}
	defer gzipReader.Close()
	expanded := &io.LimitedReader{R: gzipReader, N: maxArchiveExpanded + 1}
	archive := tar.NewReader(expanded)
	var files []SourceFile
	skipped := 0
	for {
		header, err := archive.Next()
		if expanded.N == 0 {
			return nil, 0, fmt.Errorf(githubArchiveExpandedError, maxArchiveExpanded>>20)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, errors.New("could not read the GitHub archive")
		}
		if header.Typeflag == tar.TypeDir || header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		// The archive has a single root directory named by GitHub.
		_, name, hasRoot := strings.Cut(header.Name, "/")
		if header.Typeflag != tar.TypeReg || !hasRoot || !fs.ValidPath(name) || name == "." {
			skipped++
			continue
		}
		if header.Size >= expanded.N {
			return nil, 0, fmt.Errorf(githubArchiveExpandedError, maxArchiveExpanded>>20)
		}
		data := make([]byte, header.Size)
		if _, err := io.ReadFull(archive, data); err != nil {
			return nil, 0, errors.New("could not read a file in the GitHub archive")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) != -1 {
			skipped++
			continue
		}
		files = append(files, SourceFile{Name: name, Data: data})
	}
	// Read through the gzip checksum and check both limits before accepting the archive.
	_, err = io.Copy(io.Discard, expanded)
	if expanded.N == 0 {
		return nil, 0, fmt.Errorf(githubArchiveExpandedError, maxArchiveExpanded>>20)
	}
	if err != nil {
		return nil, 0, errors.New("could not verify the GitHub archive")
	}
	if len(files) == 0 {
		return nil, 0, errors.New("repository contains no UTF-8 text files")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, skipped, nil
}
