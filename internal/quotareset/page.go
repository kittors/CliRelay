package quotareset

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// The page is written for people and has no data endpoint, but the two sections
// read here carry their facts in attributes: an id and a kind per ledger entry,
// a machine-readable deadline on the announcement. Only those are relied on;
// the wording around them is passed through as text and never interpreted.
const (
	statusSectionID = "quota-reset-status"
	ledgerSectionID = "reset-ledger"
)

const (
	// maxPageBytes is far above the page's 2.5 MB; past it something is wrong.
	maxPageBytes = 12 << 20
	// maxSectionBytes bounds what is kept of a section while it is read.
	maxSectionBytes = 1 << 20
	maxEvents       = 60
	maxTextRunes    = 400
)

// ErrLayout is returned when the page no longer has the sections read here.
var ErrLayout = errors.New("the page has changed and its reset ledger was not found")

// allowedLinkHosts are the only places an entry may link to. The page is not
// ours, so a link from it must not take a portal user just anywhere.
var allowedLinkHosts = map[string]bool{"x.com": true, "twitter.com": true, "codexradar.com": true}

// localPage is one language of the page.
type localPage struct {
	updatedAt *time.Time
	upcoming  *localUpcoming
	events    []localEvent
}

type localUpcoming struct {
	id, detail, url string
	deadline        *time.Time
}

type localEvent struct {
	id, kind, confirmed, date, title, detail, url string
}

// parsePage reads one language of the page. It stops as soon as the ledger has
// been read: the caller can then close the connection instead of downloading
// the rest.
func parsePage(r io.Reader) (localPage, error) {
	sections, err := readSections(io.LimitReader(r, maxPageBytes), statusSectionID, ledgerSectionID)
	if err != nil {
		return localPage{}, err
	}
	ledger, ok := sections[ledgerSectionID]
	if !ok {
		return localPage{}, ErrLayout
	}
	var page localPage
	walk(ledger, func(n *html.Node) bool {
		if n.Data != "li" || attr(n, "data-ledger-event") == "" {
			return true
		}
		if event, ok := parseEvent(n); ok && len(page.events) < maxEvents {
			page.events = append(page.events, event)
		}
		return false
	})
	if len(page.events) == 0 {
		// An empty ledger is not news, it is a layout nobody taught this to read.
		return localPage{}, ErrLayout
	}
	status := sections[statusSectionID]
	page.updatedAt = parseUpdatedAt(status)
	page.upcoming = parseUpcoming(status, ledger)
	return page, nil
}

func parseEvent(n *html.Node) (localEvent, bool) {
	event := localEvent{id: clip(attr(n, "data-ledger-event"), 120), kind: attr(n, "data-ledger-kind")}
	if event.kind != KindDirect && event.kind != KindCard {
		return localEvent{}, false
	}
	event.confirmed = ConfirmedOwner
	walk(n, func(c *html.Node) bool {
		switch {
		case c.Data == "time" && event.date == "":
			event.date = attr(c, "datetime")
		case hasClass(c, "qr-confirm-official"):
			event.confirmed = ConfirmedOfficial
		case hasClass(c, "qr-ledger-title"):
			// "Global reset completed · officially confirmed": who confirmed it is
			// already a field of its own.
			event.title, _, _ = strings.Cut(text(c), " · ")
			event.title = clip(event.title, 120)
		case hasClass(c, "qr-ledger-links"):
			if event.url == "" {
				event.url = firstLink(c)
			}
			return false
		case c.Data == "p" && event.detail == "":
			event.detail = clip(text(c), maxTextRunes)
		}
		return true
	})
	if _, err := time.Parse(time.DateOnly, event.date); err != nil || event.title == "" {
		return localEvent{}, false
	}
	return event, true
}

func parseUpdatedAt(status *html.Node) *time.Time {
	var at *time.Time
	walk(status, func(n *html.Node) bool {
		if at == nil && hasClass(n, "qr-updated") {
			walk(n, func(c *html.Node) bool {
				if at == nil && c.Data == "time" {
					at = parseTimestamp(attr(c, "datetime"))
				}
				return true
			})
		}
		return at == nil
	})
	return at
}

// parseUpcoming takes the announcement from the status section and its deadline
// from the ledger, which is where the page keeps it in a readable form.
func parseUpcoming(status, ledger *html.Node) *localUpcoming {
	var upcoming *localUpcoming
	walk(status, func(n *html.Node) bool {
		if id := attr(n, "data-reset-pending"); id != "" && upcoming == nil {
			upcoming = &localUpcoming{id: clip(id, 120), url: firstLink(n), detail: clip(ownText(n), maxTextRunes)}
		}
		return upcoming == nil
	})
	if upcoming == nil || upcoming.detail == "" {
		return nil
	}
	walk(ledger, func(n *html.Node) bool {
		if value := attr(n, "data-reset-deadline"); value != "" && upcoming.deadline == nil {
			upcoming.deadline = parseTimestamp(value)
		}
		return upcoming.deadline == nil
	})
	return upcoming
}

// mergePages joins the two languages by entry id. The Chinese page is the one
// its editors write first, so it decides which entries there are.
func mergePages(zh, en localPage) Page {
	english := make(map[string]localEvent, len(en.events))
	for _, event := range en.events {
		english[event.id] = event
	}
	page := Page{UpdatedAt: zh.updatedAt, Events: make([]Event, 0, len(zh.events))}
	for _, event := range zh.events {
		other := english[event.id]
		page.Events = append(page.Events, Event{
			ID: event.id, Kind: event.kind, Confirmed: event.confirmed, Date: event.date, URL: event.url,
			Title:  Text{ZH: event.title, EN: fallback(other.title, event.title)},
			Detail: Text{ZH: event.detail, EN: fallback(other.detail, event.detail)},
		})
	}
	if zh.upcoming != nil {
		detail := Text{ZH: zh.upcoming.detail, EN: zh.upcoming.detail}
		if en.upcoming != nil && en.upcoming.id == zh.upcoming.id {
			detail.EN = en.upcoming.detail
		}
		page.Upcoming = &Upcoming{ID: zh.upcoming.id, Detail: detail, Deadline: zh.upcoming.deadline, URL: zh.upcoming.url}
	}
	return page
}

// readSections returns the parsed <section> elements with the given ids and
// stops at the end of the last one.
func readSections(r io.Reader, ids ...string) (map[string]*html.Node, error) {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	found := make(map[string]*html.Node, len(ids))
	z := html.NewTokenizer(r)
	z.SetMaxBuf(maxSectionBytes)
	var (
		buf     bytes.Buffer
		current string
		depth   int
	)
	for len(found) < len(ids) {
		kind := z.Next()
		if kind == html.ErrorToken {
			if err := z.Err(); !errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("read the page: %w", err)
			}
			return found, nil
		}
		raw := append([]byte(nil), z.Raw()...)
		opens := false
		if kind == html.StartTagToken || kind == html.EndTagToken {
			token := z.Token()
			if token.Data == "section" {
				if kind == html.EndTagToken {
					depth--
				} else {
					opens = true
					if current == "" {
						for _, a := range token.Attr {
							if a.Key == "id" && wanted[a.Val] {
								current, depth = a.Val, 0
							}
						}
					}
				}
			}
		}
		if current == "" {
			continue
		}
		if opens {
			depth++
		}
		if buf.Len()+len(raw) > maxSectionBytes {
			return nil, ErrLayout
		}
		buf.Write(raw)
		if depth > 0 {
			continue
		}
		node, err := html.Parse(bytes.NewReader(buf.Bytes()))
		if err != nil {
			return nil, fmt.Errorf("parse section %s: %w", current, err)
		}
		found[current], current = node, ""
		buf.Reset()
	}
	return found, nil
}

// walk visits n and its descendants in order; visit returns whether to go into
// the element's children. Only elements are visited.
func walk(n *html.Node, visit func(*html.Node) bool) {
	if n == nil {
		return
	}
	if n.Type == html.ElementNode && !visit(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, visit)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, name := range strings.Fields(attr(n, "class")) {
		if name == class {
			return true
		}
	}
	return false
}

func text(n *html.Node) string {
	var b strings.Builder
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// ownText is the element's text without that of the links in it, which only say
// "original post".
func ownText(n *html.Node) string {
	var parts []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "a" {
			continue
		}
		if c.Type == html.TextNode {
			parts = append(parts, c.Data)
		} else {
			parts = append(parts, text(c))
		}
	}
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}

func firstLink(n *html.Node) string {
	link := ""
	walk(n, func(c *html.Node) bool {
		if link == "" && c.Data == "a" {
			link = safeLink(attr(c, "href"))
		}
		return link == ""
	})
	return link
}

func safeLink(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || !allowedLinkHosts[strings.TrimPrefix(parsed.Host, "www.")] {
		return ""
	}
	return parsed.String()
}

func parseTimestamp(value string) *time.Time {
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	at = at.UTC().Truncate(time.Second)
	return &at
}

func clip(value string, runes int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= runes {
		return value
	}
	return strings.TrimSpace(string([]rune(value)[:runes-1])) + "…"
}

func fallback(value, other string) string {
	if value == "" {
		return other
	}
	return value
}
