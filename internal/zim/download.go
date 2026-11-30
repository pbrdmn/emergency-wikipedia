package zim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

var PackAliases = map[string]string{
	"top100": "wikipedia_en_100",
	"100":    "wikipedia_en_100",
	"best":   "wikipedia_en_top",
	"top":    "wikipedia_en_top",
	"top1m":  "wikipedia_en_top1m",
	"1m":     "wikipedia_en_top1m",
}

type Pack struct {
	Name         string
	Title        string
	Summary      string
	ArticleCount int
	Size         int64
	Updated      string
	URL          string
}

type opdsFeed struct {
	Entries []struct {
		Name    string `xml:"name"`
		Title   string `xml:"title"`
		Summary string `xml:"summary"`
		Updated string `xml:"updated"`
		Count   int    `xml:"articleCount"`
		Links   []struct {
			Rel    string `xml:"rel,attr"`
			Type   string `xml:"type,attr"`
			Href   string `xml:"href,attr"`
			Length int64  `xml:"length,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

func ListPacks(ctx context.Context, ua string) ([]Pack, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://opds.library.kiwix.org/catalog/v2/entries?count=5000", nil)
	req.Header.Set("User-Agent", ua)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("kiwix catalog: http %d", resp.StatusCode)
	}
	var feed opdsFeed
	if err := xml.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return nil, err
	}
	best := make(map[string]Pack)
	for _, e := range feed.Entries {
		if !strings.HasPrefix(e.Name, "wikipedia_en") {
			continue
		}
		for _, l := range e.Links {
			if l.Type == "application/x-zim" {
				p := Pack{Name: e.Name, Title: e.Title, Summary: e.Summary, ArticleCount: e.Count, Size: l.Length, Updated: e.Updated, URL: l.Href}
				if old, ok := best[e.Name]; !ok || p.Size < old.Size {
					best[e.Name] = p
				}
			}
		}
	}
	var out []Pack
	for _, p := range best {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func Download(ctx context.Context, ua, packName, destDir string, progress func(done, total int64, name string)) (string, error) {
	target := PackAliases[strings.ToLower(packName)]
	if target == "" {
		target = packName
	}
	packs, err := ListPacks(ctx, ua)
	if err != nil {
		return "", err
	}
	var chosen *Pack
	for i := range packs {
		if strings.EqualFold(packs[i].Name, target) || strings.HasPrefix(strings.ToLower(packs[i].Name), strings.ToLower(target)) {
			if chosen == nil || packs[i].Size < chosen.Size {
				chosen = &packs[i]
			}
		}
	}
	if chosen == nil {
		return "", fmt.Errorf("no Kiwix pack matching %q", packName)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	metaURL := chosen.URL
	if strings.HasPrefix(metaURL, "/") {
		metaURL = "https://library.kiwix.org" + metaURL
	}
	meta4, err := fetchMeta4(ctx, ua, metaURL)
	if err != nil {
		return "", err
	}
	fileName := meta4.Name
	if fileName == "" {
		fileName = filepath.Base(metaURL)
		fileName = strings.TrimSuffix(fileName, ".meta4")
	}
	dest := filepath.Join(destDir, fileName)
	if fi, err := os.Stat(dest); err == nil && meta4.Size > 0 && fi.Size() == meta4.Size {
		return dest, nil
	}
	if err := downloadFile(ctx, ua, meta4.URL, dest, meta4.Size, progress); err != nil {
		return "", err
	}
	if meta4.SHA256 != "" {
		if err := verifySHA256(dest, meta4.SHA256); err != nil {
			return "", err
		}
	}
	return dest, nil
}

type metalink struct {
	Files []struct {
		Name   string `xml:"name,attr"`
		Size   int64  `xml:"size"`
		Hashes []struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"hash"`
		URLs []struct {
			Location string `xml:"location,attr"`
			Priority int    `xml:"priority,attr"`
			Value    string `xml:",chardata"`
		} `xml:"url"`
	} `xml:"file"`
}

type meta4Info struct {
	Name   string
	Size   int64
	URL    string
	SHA256 string
}

func fetchMeta4(ctx context.Context, ua, rawURL string) (meta4Info, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	req.Header.Set("User-Agent", ua)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return meta4Info{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return meta4Info{}, fmt.Errorf("metalink: http %d", resp.StatusCode)
	}
	var m metalink
	if err := xml.NewDecoder(resp.Body).Decode(&m); err != nil {
		return meta4Info{}, err
	}
	if len(m.Files) == 0 {
		return meta4Info{}, fmt.Errorf("metalink contains no files")
	}
	f := m.Files[0]
	info := meta4Info{Name: f.Name, Size: f.Size}
	for _, h := range f.Hashes {
		if strings.EqualFold(h.Type, "sha-256") {
			info.SHA256 = strings.TrimSpace(h.Value)
		}
	}
	sort.SliceStable(f.URLs, func(i, j int) bool { return f.URLs[i].Priority < f.URLs[j].Priority })
	for _, u := range f.URLs {
		if strings.HasPrefix(u.Value, "http") {
			info.URL = u.Value
			break
		}
	}
	if info.URL == "" {
		return info, fmt.Errorf("metalink contains no downloadable URL")
	}
	return info, nil
}

func downloadFile(ctx context.Context, ua, rawURL, dest string, size int64, progress func(done, total int64, name string)) error {
	var start int64
	if fi, err := os.Stat(dest); err == nil {
		start = fi.Size()
	}
	if size > 0 && start == size {
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	req.Header.Set("User-Agent", ua)
	if start > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return fmt.Errorf("download: http %d", resp.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if start > 0 && resp.StatusCode == 206 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
		start = 0
	}
	f, err := os.OpenFile(dest, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	total := size
	if total <= 0 {
		total = resp.ContentLength + start
	}
	done := start
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if progress != nil {
				progress(done, total, filepath.Base(dest))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func verifySHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", path, got, want)
	}
	return nil
}

func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func FormatProgress(done, total int64, name string) string {
	if total > 0 {
		return fmt.Sprintf("%s  %s / %s (%.1f%%)", name, HumanBytes(done), HumanBytes(total), float64(done)*100/float64(total))
	}
	return fmt.Sprintf("%s  %s", name, HumanBytes(done))
}
