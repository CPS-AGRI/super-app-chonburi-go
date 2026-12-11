package facebook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

var (
	ErrInvalidFacebookURL = errors.New("URL ต้องเป็นลิงก์โพสต์ Facebook ที่ถูกต้อง")
	ErrSSRFBlocked        = errors.New("ไม่อนุญาตให้เข้าถึงที่อยู่ IP เครือข่ายภายใน (SSRF Protection)")
	ErrFetchFailed        = errors.New("ไม่สามารถเชื่อมต่อเพื่อดึงข้อมูลจาก Facebook ได้")
	ErrContentNotFound    = errors.New("ไม่พบเนื้อหาในลิงก์ Facebook ดังกล่าว กรุณาตรวจสอบว่าเป็นโพสต์สาธารณะ")
)

type ExtractedPost struct {
	Title       string
	Content     string
	ImageURLs   []string
	PostedDate  *time.Time
	OriginalURL string
}

// ValidateFacebookURL checks domain whitelist and protects against SSRF
func ValidateFacebookURL(rawURL string) (*url.URL, error) {
	cleanURL := strings.TrimSpace(rawURL)
	if cleanURL == "" {
		return nil, ErrInvalidFacebookURL
	}

	parsed, err := url.Parse(cleanURL)
	if err != nil {
		return nil, ErrInvalidFacebookURL
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("โปรโตคอลต้องเป็น http หรือ https")
	}

	hostname := strings.ToLower(parsed.Hostname())
	validHosts := []string{
		"facebook.com",
		"www.facebook.com",
		"m.facebook.com",
		"web.facebook.com",
		"mbasic.facebook.com",
		"fb.watch",
		"fb.com",
	}

	isAllowed := false
	for _, v := range validHosts {
		if hostname == v || strings.HasSuffix(hostname, "."+v) {
			isAllowed = true
			break
		}
	}
	if !isAllowed {
		return nil, ErrInvalidFacebookURL
	}

	// Resolve IP to prevent DNS rebinding SSRF
	ips, err := net.LookupIP(hostname)
	if err == nil {
		for _, ip := range ips {
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
				return nil, ErrSSRFBlocked
			}
		}
	}

	return parsed, nil
}

// FetchFacebookPost performs lightweight multi-tier extraction of a public Facebook post
func FetchFacebookPost(ctx context.Context, targetURL string) (*ExtractedPost, error) {
	parsedURL, err := ValidateFacebookURL(targetURL)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}

	var finalPost *ExtractedPost

	// Strategy 1: Fetch with Search Engine Crawler (Facebook returns album attachments & lookaside media IDs)
	body1, err := fetchHTML(ctx, client, parsedURL.String(), "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
	if err == nil && len(body1) > 0 {
		finalPost = parseHTMLContent(body1, parsedURL.String())

		// Extract album media IDs from attachments
		reMedia := regexp.MustCompile(`https://lookaside\.fbsbx\.com/lookaside/crawler/media/\?media_id=(\d+)`)
		matches := reMedia.FindAllStringSubmatch(body1, -1)
		seen := make(map[string]bool)
		var albumPhotoIDs []string
		for _, m := range matches {
			id := m[1]
			// Avoid page IDs or duplicate photo IDs (Facebook photo IDs are 15-16 digits)
			if len(id) >= 15 && !seen[id] {
				seen[id] = true
				albumPhotoIDs = append(albumPhotoIDs, id)
				if len(albumPhotoIDs) >= 20 {
					break
				}
			}
		}

		// Concurrently resolve photo IDs to high-res CDN URLs via mobile photo page
		if len(albumPhotoIDs) > 0 {
			type resItem struct {
				index int
				url   string
			}
			resChan := make(chan resItem, len(albumPhotoIDs))
			var wg sync.WaitGroup

			for idx, pid := range albumPhotoIDs {
				wg.Add(1)
				go func(i int, photoId string) {
					defer wg.Done()
					pURL := fmt.Sprintf("https://m.facebook.com/photo.php?fbid=%s", photoId)
					pReq, pErr := http.NewRequestWithContext(ctx, http.MethodGet, pURL, nil)
					if pErr != nil {
						return
					}
					pReq.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1")
					pReq.Header.Set("Accept-Language", "th,en;q=0.9")
					pResp, pErr := client.Do(pReq)
					if pErr != nil {
						return
					}
					defer pResp.Body.Close()

					pBody, _ := io.ReadAll(pResp.Body)
					reOg := regexp.MustCompile(`<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']+)["']`)
					if m := reOg.FindStringSubmatch(string(pBody)); len(m) > 1 {
						unescaped := html.UnescapeString(m[1])
						if isHighResPhoto(unescaped) {
							resChan <- resItem{index: i, url: unescaped}
						}
					}
				}(idx, pid)
			}
			wg.Wait()
			close(resChan)

			resolvedMap := make(map[int]string)
			for item := range resChan {
				resolvedMap[item.index] = item.url
			}

			// Add resolved photos in exact sequence
			for i := 0; i < len(albumPhotoIDs); i++ {
				if u, ok := resolvedMap[i]; ok && u != "" {
					finalPost.ImageURLs = appendUniqueImage(finalPost.ImageURLs, u)
				}
			}
		}
	}

	// Strategy 2: If we still have fewer than 4 images or missing content, fetch mobile page
	if finalPost == nil || len(finalPost.ImageURLs) < 4 || finalPost.Content == "" {
		mobileURL := convertToMobileURL(parsedURL)
		body2, err := fetchHTML(ctx, client, mobileURL, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1")
		if err == nil && len(body2) > 0 {
			if refreshURL := extractMetaRefresh(body2); refreshURL != "" {
				if nextURL, err := ValidateFacebookURL(refreshURL); err == nil {
					if bodyRedirect, err := fetchHTML(ctx, client, nextURL.String(), "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"); err == nil {
						body2 = bodyRedirect
					}
				}
			}

			mobilePost := parseHTMLContent(body2, parsedURL.String())
			if mobilePost != nil {
				if finalPost == nil {
					finalPost = mobilePost
				} else {
					// Merge content if mobile has longer text
					if len(mobilePost.Content) > len(finalPost.Content) {
						finalPost.Content = mobilePost.Content
					}
					if finalPost.PostedDate == nil && mobilePost.PostedDate != nil {
						finalPost.PostedDate = mobilePost.PostedDate
					}
					// Append remaining unique images in sequence
					for _, img := range mobilePost.ImageURLs {
						finalPost.ImageURLs = appendUniqueImage(finalPost.ImageURLs, img)
					}
				}
			}
		}
	}

	if finalPost != nil && (finalPost.Content != "" || len(finalPost.ImageURLs) > 0) {
		return finalPost, nil
	}

	return nil, ErrContentNotFound
}

func extractMetaRefresh(htmlText string) string {
	metaRefreshRegex := regexp.MustCompile(`(?i)<meta\s+http-equiv=["']refresh["']\s+content=["'][^"']*url=([^"']+)["']`)
	if m := metaRefreshRegex.FindStringSubmatch(htmlText); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

func fetchHTML(ctx context.Context, client *http.Client, targetURL, userAgent string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}

	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "th,en-US;q=0.9,en;q=0.8")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusFound {
		return "", fmt.Errorf("http status: %d", resp.StatusCode)
	}

	// Read up to 2MB to prevent memory exhaustion
	limitReader := io.LimitReader(resp.Body, 2*1024*1024)
	bytes, err := io.ReadAll(limitReader)
	if err != nil {
		return "", err
	}

	return string(bytes), nil
}

func convertToMobileURL(u *url.URL) string {
	clone := *u
	clone.Host = "m.facebook.com"
	return clone.String()
}

func parseHTMLContent(htmlText, originalURL string) *ExtractedPost {
	post := &ExtractedPost{
		OriginalURL: originalURL,
		ImageURLs:   make([]string, 0),
		Title:       "", // Per user requirement: leave title empty for user manual entry
	}

	// Normalize escaped slashes and unicode in HTML/scripts
	norm := strings.ReplaceAll(htmlText, `\/`, `/`)
	norm = strings.ReplaceAll(norm, `\u0026`, `&`)
	norm = strings.ReplaceAll(norm, `\u0025`, `%`)

	// 1. Extract OpenGraph Description & Date
	ogDescRegex := regexp.MustCompile(`(?i)<meta\s+(?:property|name)=["'](?:og:description|description)["']\s+content=["'](.*?)["']`)
	if m := ogDescRegex.FindStringSubmatch(htmlText); len(m) > 1 {
		post.Content = html.UnescapeString(strings.TrimSpace(m[1]))
	}

	// 2. Extract Full Unclipped Post Content from Facebook GraphQL Relay / JSON scripts
	surrogatePairRegex := regexp.MustCompile(`\\u([dD][89abAB][0-9a-fA-F]{2})\\u([dD][c-fC-F][0-9a-fA-F]{2})`)
	singleUnicodeRegex := regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)
	unescapeJSONString := func(raw string) string {
		// Try standard JSON string unmarshaling first (correctly combines surrogate pairs into emojis)
		var decoded string
		if err := json.Unmarshal([]byte(`"`+raw+`"`), &decoded); err == nil {
			return decoded
		}

		// Fallback: decode UTF-16 surrogate pairs manually
		res := surrogatePairRegex.ReplaceAllStringFunc(raw, func(s string) string {
			m := surrogatePairRegex.FindStringSubmatch(s)
			if len(m) == 3 {
				r1, _ := strconv.ParseInt(m[1], 16, 32)
				r2, _ := strconv.ParseInt(m[2], 16, 32)
				r := utf16.DecodeRune(rune(r1), rune(r2))
				return string(r)
			}
			return s
		})

		// Decode remaining single Unicode characters
		res = singleUnicodeRegex.ReplaceAllStringFunc(res, func(s string) string {
			if val, err := strconv.ParseInt(s[2:], 16, 32); err == nil {
				return string(rune(val))
			}
			return s
		})

		res = strings.ReplaceAll(res, `\n`, "\n")
		res = strings.ReplaceAll(res, `\r`, "\r")
		res = strings.ReplaceAll(res, `\t`, "\t")
		res = strings.ReplaceAll(res, `\"`, `"`)
		res = strings.ReplaceAll(res, `\/`, `/`)
		res = strings.ReplaceAll(res, `\\`, `\`)
		return res
	}

	textRegex := regexp.MustCompile(`"text":"((?:[^"\\]|\\.)*)"`)
	textMatches := textRegex.FindAllStringSubmatch(htmlText, -1)
	for _, tm := range textMatches {
		if len(tm) > 1 && len(tm[1]) > 50 {
			candidate := unescapeJSONString(tm[1])
			candidate = strings.TrimSpace(html.UnescapeString(candidate))
			// Ignore system warnings / translations / cookies
			if strings.Contains(candidate, "JavaScript") || strings.Contains(candidate, "Cookies") || strings.Contains(candidate, "browser_error_reports") {
				continue
			}
			if len(candidate) > len(post.Content) {
				post.Content = candidate
			}
		}
	}

	// 3. Extract JSON-LD schema (application/ld+json)
	jsonLdRegex := regexp.MustCompile(`(?s)<script\s+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	matches := jsonLdRegex.FindAllStringSubmatch(htmlText, -1)
	for _, match := range matches {
		if len(match) > 1 {
			var data map[string]interface{}
			if err := json.Unmarshal([]byte(match[1]), &data); err == nil {
				if articleBody, ok := data["articleBody"].(string); ok && len(articleBody) > len(post.Content) {
					post.Content = html.UnescapeString(strings.TrimSpace(articleBody))
				}
				if datePub, ok := data["datePublished"].(string); ok {
					if t, err := time.Parse(time.RFC3339, datePub); err == nil {
						post.PostedDate = &t
					}
				}
				// Images in schema (keep order)
				if imgArr, ok := data["image"].([]interface{}); ok {
					for _, item := range imgArr {
						if imgURL, ok := item.(string); ok && isHighResPhoto(imgURL) {
							post.ImageURLs = appendUniqueImage(post.ImageURLs, imgURL)
						}
					}
				} else if singleImg, ok := data["image"].(string); ok && isHighResPhoto(singleImg) {
					post.ImageURLs = appendUniqueImage(post.ImageURLs, singleImg)
				}
			}
		}
	}

	// 3. Slot 1 Priority: Extract OpenGraph Image (Always the primary cover photo on Facebook)
	ogImageRegex := regexp.MustCompile(`(?i)<meta\s+(?:property|name)=["'](?:og:image|og:image:url)["']\s+content=["'](.*?)["']`)
	if m := ogImageRegex.FindStringSubmatch(htmlText); len(m) > 1 {
		cleanImg := html.UnescapeString(strings.TrimSpace(m[1]))
		if isHighResPhoto(cleanImg) {
			// Ensure primary cover image is first
			post.ImageURLs = prependUniqueImage(post.ImageURLs, cleanImg)
		}
	}

	// 4. Slots 2, 3, 4+: Extract Album Photos in exact document sequence from normalized HTML
	fbcdnRegex := regexp.MustCompile(`https://scontent[a-zA-Z0-9.\-_]*\.fbcdn\.net/[a-zA-Z0-9.\-_/?&=%]+`)
	fbcdnMatches := fbcdnRegex.FindAllString(norm, -1)
	for _, raw := range fbcdnMatches {
		unescaped := html.UnescapeString(raw)
		if isHighResPhoto(unescaped) {
			post.ImageURLs = appendUniqueImage(post.ImageURLs, unescaped)
			if len(post.ImageURLs) >= 10 {
				break
			}
		}
	}

	return post
}

func isHighResPhoto(u string) bool {
	if len(u) < 40 {
		return false
	}
	lower := strings.ToLower(u)
	// Filter out small avatars, icons, emojis, silhouettes, keyframe reactions, and system assets
	if strings.Contains(lower, "p50x50") || strings.Contains(lower, "p100x100") || strings.Contains(lower, "s50x50") ||
		strings.Contains(lower, "p160x160") || strings.Contains(lower, "p200x200") || strings.Contains(lower, "s200x200") ||
		strings.Contains(lower, "p320x320") || strings.Contains(lower, "s320x320") ||
		strings.Contains(lower, "s24x24") || strings.Contains(lower, "s32x32") || strings.Contains(lower, "s40x40") || strings.Contains(lower, "s60x60") ||
		strings.Contains(lower, "ctp=s") || strings.Contains(lower, "84628273_176159830277856") ||
		strings.Contains(lower, "/v/t1.") || strings.Contains(lower, "t1.30497-1") || strings.Contains(lower, ".kf") ||
		strings.Contains(lower, "profile") || strings.Contains(lower, "emoji.php") ||
		strings.Contains(lower, "rsrc.php") || strings.Contains(lower, "safe_image.php") ||
		strings.Contains(lower, "static.xx.fbcdn.net") || strings.Contains(lower, "c0.0.100.100") ||
		strings.Contains(lower, "c0.0.50.50") || strings.Contains(lower, "c379.0.") {
		return false
	}

	// Must be a valid photo format on Facebook CDN
	hasExt := strings.Contains(lower, ".jpg") || strings.Contains(lower, ".jpeg") || strings.Contains(lower, ".png") || strings.Contains(lower, ".webp")
	hasSig := strings.Contains(lower, "oe=") || strings.Contains(lower, "oh=") || strings.Contains(lower, "_nc_cat=")
	return hasExt || hasSig
}

func prependUniqueImage(list []string, candidate string) []string {
	clean := strings.TrimSpace(candidate)
	if clean == "" || !strings.HasPrefix(clean, "http") {
		return list
	}
	for i, existing := range list {
		if existing == clean {
			if i == 0 {
				return list
			}
			// Move to front
			return append([]string{clean}, append(list[:i], list[i+1:]...)...)
		}
	}
	return append([]string{clean}, list...)
}

func appendUniqueImage(list []string, candidate string) []string {
	clean := strings.TrimSpace(candidate)
	if clean == "" || !strings.HasPrefix(clean, "http") {
		return list
	}

	// Deduplicate
	for _, existing := range list {
		if existing == clean {
			return list
		}
	}

	// Limit to max 25 images
	if len(list) >= 25 {
		return list
	}

	return append(list, clean)
}
