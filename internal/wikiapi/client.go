package wikiapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
)

type Client struct {
	http    *http.Client
	limiter *rate.Limiter
	ua      string
	lang    string
	apiURL  string
}

type Candidate struct {
	Title string
	Views int64
	Rank  int
}

type Page struct {
	Title    string
	PageID   int64
	Views    int64
	Rank     int
	Redirect bool
}

type Parsed struct {
	Title      string
	PageID     int64
	RevisionID int64
	HTML       string
}

func New(ua, lang string) *Client {
	if lang == "" {
		lang = "en"
	}
	return &Client{
		http:    &http.Client{Timeout: 60 * time.Second},
		limiter: rate.NewLimiter(rate.Limit(4), 6),
		ua:      ua,
		lang:    lang,
		apiURL:  fmt.Sprintf("https://%s.wikipedia.org/w/api.php", lang),
	}
}

func (c *Client) TopCandidates(ctx context.Context, months int, progress func(done, total int, detail string)) ([]Candidate, error) {
	if months <= 0 {
		months = 24
	}
	byTitle := make(map[string]*Candidate)
	now := time.Now().UTC()
	for i := 1; i <= months; i++ {
		if progress != nil {
			progress(i-1, months, "")
		}
		t := now.AddDate(0, -i, 0)
		u := fmt.Sprintf("https://wikimedia.org/api/rest_v1/metrics/pageviews/top/%s.wikipedia/all-access/%d/%02d/all-days", c.lang, t.Year(), int(t.Month()))
		var resp struct {
			Items []struct {
				Articles []struct {
					Article string `json:"article"`
					Views   int64  `json:"views"`
					Rank    int    `json:"rank"`
				} `json:"articles"`
			} `json:"items"`
		}
		if err := c.getJSON(ctx, u, &resp); err != nil {
			// A missing month should not abort the whole ranking.
			if progress != nil {
				progress(i, months, fmt.Sprintf("%d-%02d (unavailable)", t.Year(), int(t.Month())))
			}
			continue
		}
		if len(resp.Items) == 0 {
			if progress != nil {
				progress(i, months, fmt.Sprintf("%d-%02d", t.Year(), int(t.Month())))
			}
			continue
		}
		for _, a := range resp.Items[0].Articles {
			title := cleanTitle(a.Article)
			if title == "" || excludedTitle(title) {
				continue
			}
			cc := byTitle[strings.ToLower(title)]
			if cc == nil {
				cc = &Candidate{Title: title, Rank: a.Rank}
				byTitle[strings.ToLower(title)] = cc
			}
			cc.Views += a.Views
			if a.Rank > 0 && (cc.Rank == 0 || a.Rank < cc.Rank) {
				cc.Rank = a.Rank
			}
		}
		if progress != nil {
			progress(i, months, fmt.Sprintf("%d-%02d", t.Year(), int(t.Month())))
		}
	}
	out := make([]Candidate, 0, len(byTitle))
	for _, v := range byTitle {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Views == out[j].Views {
			return out[i].Title < out[j].Title
		}
		return out[i].Views > out[j].Views
	})
	for i := range out {
		out[i].Rank = i + 1
	}
	return out, nil
}

func (c *Client) ResolveTitles(ctx context.Context, candidates []Candidate, progress func(done, total int, detail string)) ([]Page, error) {
	const batch = 50
	byLower := make(map[string]Candidate, len(candidates))
	for _, c := range candidates {
		byLower[strings.ToLower(c.Title)] = c
	}
	seen := make(map[string]bool)
	var pages []Page
	batches := (len(candidates) + batch - 1) / batch
	batchNo := 0
	for start := 0; start < len(candidates); start += batch {
		if progress != nil {
			progress(batchNo, batches, "")
		}
		end := start + batch
		if end > len(candidates) {
			end = len(candidates)
		}
		titles := make([]string, 0, end-start)
		for _, c := range candidates[start:end] {
			titles = append(titles, c.Title)
		}
		vals := url.Values{
			"action":        {"query"},
			"format":        {"json"},
			"formatversion": {"2"},
			"redirects":     {"1"},
			"prop":          {"info"},
			"titles":        {strings.Join(titles, "|")},
		}
		var resp struct {
			Query struct {
				Normalized []struct{ From, To string } `json:"normalized"`
				Redirects  []struct{ From, To string } `json:"redirects"`
				Pages      []struct {
					Title   string `json:"title"`
					PageID  int64  `json:"pageid"`
					NS      int    `json:"ns"`
					Missing bool   `json:"missing"`
					Invalid bool   `json:"invalid"`
				} `json:"pages"`
			} `json:"query"`
			Error *struct {
				Code string `json:"code"`
				Info string `json:"info"`
			} `json:"error"`
		}
		if err := c.postJSON(ctx, c.apiURL, vals, &resp); err != nil {
			return nil, err
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("wikipedia resolve: %s: %s", resp.Error.Code, resp.Error.Info)
		}
		canonical := make(map[string]string)
		for _, n := range resp.Query.Normalized {
			canonical[strings.ToLower(n.From)] = n.To
		}
		for _, r := range resp.Query.Redirects {
			canonical[strings.ToLower(r.From)] = r.To
		}
		pageByTitle := make(map[string]Page)
		for _, p := range resp.Query.Pages {
			if p.PageID == 0 || p.NS != 0 || p.Missing || p.Invalid {
				continue
			}
			orig := byLower[strings.ToLower(p.Title)]
			pageByTitle[strings.ToLower(p.Title)] = Page{
				Title: p.Title, PageID: p.PageID, Views: orig.Views, Rank: orig.Rank, Redirect: true,
			}
		}
		for _, t := range titles {
			key := strings.ToLower(t)
			if v, ok := canonical[key]; ok {
				key = strings.ToLower(v)
			}
			if p, ok := pageByTitle[key]; ok && !seen[strings.ToLower(p.Title)] {
				seen[strings.ToLower(p.Title)] = true
				pages = append(pages, p)
			}
		}
		batchNo++
		if progress != nil {
			progress(batchNo, batches, "")
		}
	}
	return pages, nil
}

func (c *Client) Parse(ctx context.Context, title string) (Parsed, error) {
	vals := url.Values{
		"action":             {"parse"},
		"format":             {"json"},
		"formatversion":      {"2"},
		"page":               {title},
		"prop":               {"text|revid"},
		"redirects":          {"1"},
		"disableeditsection": {"1"},
		"disabletoc":         {"1"},
		"disablelimitreport": {"1"},
		"maxlag":             {"5"},
	}
	var resp struct {
		Parse struct {
			Title  string `json:"title"`
			PageID int64  `json:"pageid"`
			RevID  int64  `json:"revid"`
			Text   string `json:"text"`
		} `json:"parse"`
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
	}
	if err := c.postJSON(ctx, c.apiURL, vals, &resp); err != nil {
		return Parsed{}, err
	}
	if resp.Error != nil {
		return Parsed{}, fmt.Errorf("wikipedia parse %q: %s: %s", title, resp.Error.Code, resp.Error.Info)
	}
	if resp.Parse.Text == "" {
		return Parsed{}, fmt.Errorf("wikipedia parse %q: empty response", title)
	}
	return Parsed{Title: resp.Parse.Title, PageID: resp.Parse.PageID, RevisionID: resp.Parse.RevID, HTML: resp.Parse.Text}, nil
}

type ImageInfo struct {
	URL string
	Alt string
}

// FetchImage downloads a page image with a size cap and the same polite
// rate limiting used for API requests.
func (c *Client) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return nil, "", fmt.Errorf("unsupported image URL")
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "image/*")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("image: http %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("empty image")
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		ct = http.DetectContentType(data)
	}
	if !strings.HasPrefix(ct, "image/") {
		return nil, "", fmt.Errorf("not an image: %s", ct)
	}
	return data, ct, nil
}

// PageImages returns the Wikimedia thumbnail for each title using batched
// pageimages queries. It is used to enrich libraries built before images were
// enabled.
func (c *Client) PageImages(ctx context.Context, titles []string) (map[string]ImageInfo, error) {
	const batch = 50
	out := make(map[string]ImageInfo)
	for start := 0; start < len(titles); start += batch {
		end := start + batch
		if end > len(titles) {
			end = len(titles)
		}
		vals := url.Values{
			"action":        {"query"},
			"format":        {"json"},
			"formatversion": {"2"},
			"prop":          {"pageimages"},
			"piprop":        {"thumbnail|name"},
			"pithumbsize":   {"640"},
			"titles":        {strings.Join(titles[start:end], "|")},
		}
		var resp struct {
			Query struct {
				Pages []struct {
					Title     string `json:"title"`
					PageImage string `json:"pageimage"`
					Thumbnail *struct {
						Source string `json:"source"`
					} `json:"thumbnail"`
				} `json:"pages"`
			} `json:"query"`
			Error *struct {
				Code string `json:"code"`
				Info string `json:"info"`
			} `json:"error"`
		}
		if err := c.postJSON(ctx, c.apiURL, vals, &resp); err != nil {
			return out, err
		}
		if resp.Error != nil {
			return out, fmt.Errorf("wikipedia pageimages: %s: %s", resp.Error.Code, resp.Error.Info)
		}
		for _, p := range resp.Query.Pages {
			if p.Thumbnail != nil && p.Thumbnail.Source != "" {
				out[strings.ToLower(p.Title)] = ImageInfo{URL: p.Thumbnail.Source, Alt: strings.TrimSpace(p.PageImage)}
			}
		}
	}
	return out, nil
}

type ImageAttribution struct {
	Author     string
	License    string
	LicenseURL string
}

// CommonsFilename extracts the source filename from a Wikimedia image URL.
func CommonsFilename(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	name := parts[len(parts)-1]
	if strings.Contains(u.Path, "/thumb/") && len(parts) >= 3 {
		name = parts[len(parts)-2]
	}
	name, _ = url.PathUnescape(name)
	return name
}

// ImageMetadata fetches author and license metadata from Wikimedia Commons.
func (c *Client) ImageMetadata(ctx context.Context, sourceURL string) (ImageAttribution, error) {
	name := CommonsFilename(sourceURL)
	if name == "" {
		return ImageAttribution{}, fmt.Errorf("cannot determine image filename")
	}
	vals := url.Values{
		"action":        {"query"},
		"format":        {"json"},
		"formatversion": {"2"},
		"prop":          {"imageinfo"},
		"iiprop":        {"extmetadata"},
		"titles":        {"File:" + name},
	}
	var resp struct {
		Query struct {
			Pages []struct {
				ImageInfo []struct {
					ExtMetadata map[string]struct {
						Value string `json:"value"`
					} `json:"extmetadata"`
				} `json:"imageinfo"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := c.postJSON(ctx, "https://commons.wikimedia.org/w/api.php", vals, &resp); err != nil {
		return ImageAttribution{}, err
	}
	if len(resp.Query.Pages) == 0 || len(resp.Query.Pages[0].ImageInfo) == 0 {
		return ImageAttribution{}, fmt.Errorf("no image metadata")
	}
	meta := resp.Query.Pages[0].ImageInfo[0].ExtMetadata
	clean := func(s string) string {
		s = tagRE.ReplaceAllString(s, "")
		return strings.TrimSpace(html.UnescapeString(s))
	}
	return ImageAttribution{
		Author:     clean(meta["Artist"].Value),
		License:    clean(meta["LicenseShortName"].Value),
		LicenseURL: clean(meta["LicenseUrl"].Value),
	}, nil
}

// Revisions returns the current main-slot revision ID for each title.
func (c *Client) Revisions(ctx context.Context, titles []string) (map[string]int64, error) {
	const batch = 50
	out := make(map[string]int64)
	for start := 0; start < len(titles); start += batch {
		end := start + batch
		if end > len(titles) {
			end = len(titles)
		}
		vals := url.Values{
			"action":        {"query"},
			"format":        {"json"},
			"formatversion": {"2"},
			"prop":          {"revisions"},
			"rvprop":        {"ids"},
			"titles":        {strings.Join(titles[start:end], "|")},
		}
		var resp struct {
			Query struct {
				Pages []struct {
					Title     string `json:"title"`
					Missing   bool   `json:"missing"`
					Revisions []struct {
						RevID int64 `json:"revid"`
					} `json:"revisions"`
				} `json:"pages"`
			} `json:"query"`
			Error *struct {
				Code string `json:"code"`
				Info string `json:"info"`
			} `json:"error"`
		}
		if err := c.postJSON(ctx, c.apiURL, vals, &resp); err != nil {
			return out, err
		}
		if resp.Error != nil {
			return out, fmt.Errorf("wikipedia revisions: %s: %s", resp.Error.Code, resp.Error.Info)
		}
		for _, p := range resp.Query.Pages {
			if p.Missing || len(p.Revisions) == 0 {
				continue
			}
			out[strings.ToLower(p.Title)] = p.Revisions[0].RevID
		}
	}
	return out, nil
}

var tagRE = regexp.MustCompile(`<[^>]+>`)

func (c *Client) Search(ctx context.Context, term string, limit int) ([]model.SearchCandidate, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	vals := url.Values{
		"action":        {"query"},
		"format":        {"json"},
		"formatversion": {"2"},
		"list":          {"search"},
		"srsearch":      {term},
		"srlimit":       {strconv.Itoa(limit)},
		"srnamespace":   {"0"},
	}
	var resp struct {
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				PageID  int64  `json:"pageid"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"query"`
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
	}
	if err := c.postJSON(ctx, c.apiURL, vals, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("wikipedia search: %s: %s", resp.Error.Code, resp.Error.Info)
	}
	out := make([]model.SearchCandidate, 0, len(resp.Query.Search))
	for _, s := range resp.Query.Search {
		out = append(out, model.SearchCandidate{
			Title: s.Title, PageID: s.PageID,
			Snippet: strings.TrimSpace(html.UnescapeString(tagRE.ReplaceAllString(s.Snippet, ""))),
		})
	}
	return out, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	return c.do(req, out)
}

func (c *Client) postJSON(ctx context.Context, endpoint string, vals url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(vals.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if err := c.limiter.Wait(req.Context()); err != nil {
			return err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			if !sleepRetry(req.Context(), attempt, 0) {
				return err
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("http %d", resp.StatusCode)
			retryAfter, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			if !sleepRetry(req.Context(), attempt, time.Duration(retryAfter)*time.Second) {
				return lastErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("request failed")
	}
	return lastErr
}

func sleepRetry(ctx context.Context, attempt int, serverWait time.Duration) bool {
	d := serverWait
	if d == 0 {
		d = time.Duration(1<<uint(attempt)) * 500 * time.Millisecond
		if d > 15*time.Second {
			d = 15 * time.Second
		}
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func cleanTitle(s string) string {
	s, _ = url.PathUnescape(s)
	s = strings.ReplaceAll(s, "_", " ")
	return strings.TrimSpace(s)
}

func excludedTitle(t string) bool {
	if t == "" || t == "-" || strings.EqualFold(t, "Main Page") || strings.EqualFold(t, "404.php") {
		return true
	}
	parts := strings.SplitN(t, ":", 2)
	if len(parts) == 2 {
		switch strings.ToLower(strings.TrimSpace(parts[0])) {
		case "special", "wikipedia", "file", "image", "template", "help", "category", "portal", "talk", "draft", "module", "mediawiki", "user", "book", "timedtext":
			return true
		}
	}
	return false
}
