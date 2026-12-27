package quotareset

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// SourceURL is the page the news comes from, as shown to a person.
	SourceURL = "https://codexradar.com/#quota-reset"

	pageZH = "https://codexradar.com/"
	pageEN = "https://codexradar.com/en/"

	// readEvery is how often the page is read while somebody may see the news.
	// Its editors touch it a few times a day.
	readEvery = 15 * time.Minute
	// tickEvery is how often the watcher looks whether a reading is due, which is
	// also how long the first one takes after a tenant switches the news on.
	tickEvery = time.Minute
	// StaleAfter is when a reading is old enough to say so.
	StaleAfter = 2 * time.Hour

	startDelay = 60 * time.Second
	readBudget = 45 * time.Second
)

// WatcherOptions configures NewWatcher.
type WatcherOptions struct {
	Store interface {
		Load(context.Context) (Feed, bool, error)
		Save(context.Context, Feed) error
	}
	// Wanted reports whether anybody is allowed to see the news. Nobody else's
	// page is read for nobody.
	Wanted func(context.Context) (bool, error)
	// IsLeader says whether this node does the reading. Nil means always.
	IsLeader func() bool
	// Client is asked before every reading, so a changed proxy applies.
	Client func() *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// PageZH and PageEN replace the addresses in tests.
	PageZH, PageEN string
}

// Watcher keeps the stored feed current.
type Watcher struct {
	opts   WatcherOptions
	mu     sync.Mutex
	cancel context.CancelFunc
}

// NewWatcher builds a watcher. It does nothing until Start (or RunOnce).
func NewWatcher(opts WatcherOptions) *Watcher {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.PageZH == "" {
		opts.PageZH = pageZH
	}
	if opts.PageEN == "" {
		opts.PageEN = pageEN
	}
	return &Watcher{opts: opts}
}

// Start runs until Stop. Starting a running watcher restarts it.
func (w *Watcher) Start() {
	if w == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.mu.Lock()
	previous := w.cancel
	w.cancel = cancel
	w.mu.Unlock()
	if previous != nil {
		previous()
	}
	go w.loop(ctx)
}

// Stop ends the loop and abandons a reading in progress.
func (w *Watcher) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (w *Watcher) loop(ctx context.Context) {
	timer := time.NewTimer(startDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		w.RunOnce(ctx)
		timer.Reset(tickEvery)
	}
}

// RunOnce reads the page if this node is the one to do it, somebody may see the
// news and the last attempt is long enough ago. A failure keeps the last good
// reading and records why.
func (w *Watcher) RunOnce(ctx context.Context) {
	if w.opts.IsLeader != nil && !w.opts.IsLeader() {
		return
	}
	if wanted, err := w.opts.Wanted(ctx); err != nil || !wanted {
		if err != nil && ctx.Err() == nil {
			log.WithError(err).Debug("quota reset feed: could not tell whether it is wanted")
		}
		return
	}
	feed, _, err := w.opts.Store.Load(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("quota reset feed: could not be loaded")
		}
		return
	}
	now := w.opts.Now().UTC()
	if last := feed.lastTried(); !last.IsZero() && now.Sub(last) < readEvery && !now.Before(last) {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, readBudget)
	page, err := w.read(readCtx)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		// Once per outage: the reading is retried four times an hour.
		if feed.FailedAt == nil {
			log.WithError(err).Warn("quota reset feed: the page could not be read")
		}
		feed.FailedAt, feed.Error = &now, err.Error()
	} else {
		feed = Feed{Page: page, CheckedAt: now}
	}
	if err := w.opts.Store.Save(ctx, feed); err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("quota reset feed: could not be saved")
	}
}

func (f Feed) lastTried() time.Time {
	if f.FailedAt != nil && f.FailedAt.After(f.CheckedAt) {
		return *f.FailedAt
	}
	return f.CheckedAt
}

// Stale reports whether the last good reading is too old to be called current.
func (f Feed) Stale(now time.Time) bool { return now.Sub(f.CheckedAt) > StaleAfter }

func (w *Watcher) read(ctx context.Context) (Page, error) {
	client := w.opts.Client()
	zh, err := readPage(ctx, client, w.opts.PageZH)
	if err != nil {
		return Page{}, err
	}
	// The English edition only adds wording. Without it the Chinese one is shown.
	en, err := readPage(ctx, client, w.opts.PageEN)
	if err != nil {
		if ctx.Err() != nil {
			return Page{}, err
		}
		log.WithError(err).Debug("quota reset feed: the English edition could not be read")
		en = localPage{}
	}
	return mergePages(zh, en), nil
}

func readPage(ctx context.Context, client *http.Client, address string) (localPage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return localPage{}, err
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; quota-reset-reader/1.0)")
	resp, err := client.Do(req)
	if err != nil {
		return localPage{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return localPage{}, fmt.Errorf("the page answered %s", resp.Status)
	}
	page, err := parsePage(resp.Body)
	if err != nil && ctx.Err() != nil {
		return localPage{}, errors.Join(ctx.Err(), err)
	}
	return page, err
}
