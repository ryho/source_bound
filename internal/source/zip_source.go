package source

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	legacyzip "github.com/tinyrange/trex/archive/zip"
)

const maxZIPArchiveBytes = 32 << 20

const zipArchiveExpandedError = "This ZIP archive exceeds the %d MiB limit after decompression. SourceBound checks the full archive before selecting files for the book. Remove files you don't need from the ZIP and try again."

func ZipSource(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || !strings.EqualFold(path.Ext(u.Path), ".zip") || len(raw) > 1024 {
		return "", false
	}
	u.Host = strings.ToLower(u.Host)
	return u.String(), true
}

func IsZipSource(source string) bool {
	_, ok := ZipSource(source)
	return ok
}

func RepositorySource(raw string) (string, error) {
	if source, ok := ZipSource(raw); ok {
		return source, nil
	}
	slug, err := GithubRepositorySlug(raw)
	if err != nil {
		return "", errors.New("Enter a GitHub repository URL or a public HTTPS link ending in .zip")
	}
	return slug, nil
}

func RepositorySourceURL(source string) string {
	if u, ok := ZipSource(source); ok {
		return u
	}
	return "https://github.com/" + source
}

var excludedZipNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

var zipIPv6Global = netip.MustParsePrefix("2000::/3")

func dialZipHost(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("ZIP downloads require public HTTPS")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !zipIPv6Global.Contains(ip) || ip.Is4() && ip.As4()[0] == 0 {
			continue
		}
		excluded := false
		for _, prefix := range excludedZipNetworks {
			if prefix.Contains(ip) {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("ZIP host is unreachable on a public HTTPS address")
}

func FetchZipSource(ctx context.Context, source string) ([]SourceFile, int, string, error) {
	transport := &http.Transport{DialContext: dialZipHost}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || r.URL.Scheme != "https" || r.URL.User != nil || r.URL.Port() != "" {
			return errors.New("ZIP redirect must use public HTTPS")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, "", fmt.Errorf("Could not download ZIP: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, "", fmt.Errorf("ZIP host returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxZIPArchiveBytes+1))
	if err != nil {
		return nil, 0, "", err
	}
	if len(data) > maxZIPArchiveBytes {
		return nil, 0, "", errors.New("ZIP exceeds 32 MiB")
	}
	files, skipped, err := readZipSource(data)
	return files, skipped, fmt.Sprintf("%x", sha256.Sum256(data)), err
}

func readZipSource(data []byte) ([]SourceFile, int, error) {
	var files []SourceFile
	seen := map[string]bool{}
	remaining := int64(maxArchiveExpanded)
	skipped, entries := 0, 0
	var walk func([]byte, string, bool) error
	walk = func(data []byte, prefix string, nested bool) error {
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return errors.New("Could not open ZIP archive")
		}
		for _, entry := range archive.File {
			entries++
			if entries > 10000 {
				return errors.New("ZIP contains more than 10,000 entries")
			}
			if entry.FileInfo().IsDir() {
				continue
			}
			if !entry.Mode().IsRegular() || !fs.ValidPath(entry.Name) || entry.Name == "." || strings.ContainsAny(entry.Name, "\\\r\n\x00") {
				skipped++
				continue
			}
			if entry.UncompressedSize64 > uint64(remaining) {
				return fmt.Errorf(zipArchiveExpandedError, maxArchiveExpanded>>20)
			}
			contents, err := readZipEntry(entry)
			if err != nil {
				return fmt.Errorf("ZIP entry %s: %w", entry.Name, err)
			}
			remaining -= int64(len(contents))
			if remaining < 0 {
				return fmt.Errorf(zipArchiveExpandedError, maxArchiveExpanded>>20)
			}
			name := prefix + entry.Name
			if !nested && strings.EqualFold(path.Ext(name), ".zip") {
				if err := walk(contents, strings.TrimSuffix(name, path.Ext(name))+"/", true); err != nil {
					return fmt.Errorf("Nested ZIP %s: %w", name, err)
				}
				continue
			}
			if !utf8.Valid(contents) || bytes.IndexByte(contents, 0) >= 0 {
				skipped++
				continue
			}
			if seen[name] {
				return errors.New("ZIP contains duplicate file paths")
			}
			seen[name] = true
			files = append(files, SourceFile{Name: name, Data: contents})
		}
		return nil
	}
	if err := walk(data, "", false); err != nil {
		return nil, 0, err
	}
	if len(files) == 0 {
		return nil, skipped, errors.New("ZIP contains no UTF-8 text files")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, skipped, nil
}

func readZipEntry(entry *zip.File) ([]byte, error) {
	if entry.Flags&1 != 0 {
		return nil, errors.New("encrypted ZIP entries are unsupported")
	}
	contents := make([]byte, int(entry.UncompressedSize64))
	if entry.Method == 1 || entry.Method == 6 {
		// Historical PKZIP Shrink and Implode entries.
		if _, err := io.ReadFull(io.NewSectionReader(legacyzip.NewEntry(entry), 0, int64(len(contents))), contents); err != nil {
			return nil, err
		}
	} else {
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		if _, err := io.ReadFull(reader, contents); err != nil {
			return nil, err
		}
	}
	if crc32.ChecksumIEEE(contents) != entry.CRC32 {
		return nil, zip.ErrChecksum
	}
	return contents, nil
}
