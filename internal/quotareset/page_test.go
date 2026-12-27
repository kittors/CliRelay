package quotareset

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// samplePage has the markup of the real page around the two sections, with
// wording of its own.
func samplePage(lang string) string {
	word := func(zh, en string) string {
		if lang == "en" {
			return en
		}
		return zh
	}
	return `<!doctype html><html><head><script>var a = "<section id='reset-ledger'>";</script></head><body>
<section id="other"><section>nested</section></section>
<section class="qr-section qr-status" id="quota-reset-status"><div><p class="qr-updated">x <time datetime="2026-12-27T10:01:07.543415+08:00">10:01</time></p></div>
<p class="qr-track-detail" data-reset-pending="x:9">` + word("下一轮最迟周一落地。", "The next one lands by Monday.") + ` <a href="https://x.com/someone/status/9">` + word("原帖", "Post") + `</a></p></section>
<section id="reset-ledger"><p><strong data-reset-deadline="2026-12-28T08:00:00+08:00">…</strong></p><ol>
<li data-ledger-event="x:2" data-ledger-kind="direct" data-date-basis="confirmation"><details><summary><time datetime="2026-12-27">d</time>
<span class="qr-confirm qr-confirm-official">o</span><span class="qr-ledger-title">` + word("第二轮重置已完成 · 某人确认", "Second reset completed · Confirmed by someone") + `</span></summary>
<div><p>` + word("到账时间未知。", "Delivery times are <b>unknown</b>.") + `</p><p class="qr-ledger-links"><a href="javascript:alert(1)">1</a><a href="https://x.com/someone/status/2">2</a></p></div></details></li>
<li data-ledger-event="owner:1" data-ledger-kind="card" data-date-basis="ledger"><time datetime="2026-12-15">d</time><span class="qr-confirm qr-confirm-owner">w</span>
<span class="qr-ledger-title">` + word("重置卡已发放", "Card issued") + `</span><div><p>…</p><p class="qr-ledger-links"><a href="https://evil.example/x">1</a></p></div></li>
<li data-ledger-event="bad" data-ledger-kind="surprise"><time datetime="2026-12-14">d</time><span class="qr-ledger-title">?</span></li>
<li data-ledger-event="undated" data-ledger-kind="direct"><time datetime="soon">d</time><span class="qr-ledger-title">?</span></li>
</ol></section>`
}

func TestParsePageReadsTheLedgerAndTheAnnouncement(t *testing.T) {
	zh, err := parsePage(strings.NewReader(samplePage("zh")))
	if err != nil {
		t.Fatal(err)
	}
	en, err := parsePage(strings.NewReader(samplePage("en")))
	if err != nil {
		t.Fatal(err)
	}
	page := mergePages(zh, en)
	if got := page.UpdatedAt; got == nil || !got.Equal(time.Date(2026, 12, 27, 2, 1, 7, 0, time.UTC)) {
		t.Fatalf("updated at %v", got)
	}
	if len(page.Events) != 2 {
		t.Fatalf("events: %+v, want the two that can be read", page.Events)
	}
	want := Event{ID: "x:2", Kind: KindDirect, Confirmed: ConfirmedOfficial, Date: "2026-12-27", URL: "https://x.com/someone/status/2",
		Title:  Text{ZH: "第二轮重置已完成", EN: "Second reset completed"},
		Detail: Text{ZH: "到账时间未知。", EN: "Delivery times are unknown."}}
	if page.Events[0] != want {
		t.Fatalf("first event\n got %+v\nwant %+v", page.Events[0], want)
	}
	if card := page.Events[1]; card.Kind != KindCard || card.Confirmed != ConfirmedOwner || card.URL != "" {
		t.Fatalf("card %+v, want one the owner confirmed and no link to a stranger", card)
	}
	up := page.Upcoming
	if up == nil || up.Detail != (Text{ZH: "下一轮最迟周一落地。", EN: "The next one lands by Monday."}) || up.URL != "https://x.com/someone/status/9" ||
		up.Deadline == nil || !up.Deadline.Equal(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("upcoming %+v", up)
	}
}

func TestParsePageRefusesALayoutItDoesNotKnow(t *testing.T) {
	for name, page := range map[string]string{
		"no ledger":    `<section id="quota-reset-status">x</section>`,
		"empty ledger": `<section id="reset-ledger"><ol></ol></section>`,
		"cut off":      samplePage("zh")[:900],
	} {
		if _, err := parsePage(strings.NewReader(page)); !errors.Is(err, ErrLayout) {
			t.Errorf("%s: %v, want ErrLayout", name, err)
		}
	}
}

func TestParsePageStopsReadingAfterTheLedger(t *testing.T) {
	rest := &countingReader{r: strings.NewReader(strings.Repeat("<p>more</p>", 1<<17))}
	if _, err := parsePage(io.MultiReader(strings.NewReader(samplePage("zh")), rest)); err != nil {
		t.Fatal(err)
	}
	if rest.n > 64<<10 {
		t.Fatalf("read %d bytes past the ledger", rest.n)
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestWavesGroupWhatTheAccountsSaw(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC) }
	due := at(31, 0, 0)
	refills := []Refill{
		// Everyone within an hour and a half: one wave.
		{"a", at(26, 6, 54), due}, {"b", at(26, 6, 54), due}, {"c", at(26, 8, 23), due},
		// The next day, and only two of the three.
		{"a", at(27, 6, 39), due}, {"b", at(27, 6, 40), due},
		// One account alone spent a reset card of its own.
		{"a", at(24, 8, 22), due},
		// An ordinary weekly refill, seen a little before it was due.
		{"b", at(20, 6, 0), at(20, 6, 5)}, {"c", at(20, 6, 0), at(20, 6, 5)},
	}
	waves := Waves(refills, 3)
	if len(waves) != 2 {
		t.Fatalf("waves %+v, want 2", waves)
	}
	if w := waves[0]; !w.StartedAt.Equal(at(27, 6, 39)) || !w.EndedAt.Equal(at(27, 6, 40)) || w.Accounts != 2 || w.Share() < 0.66 || w.Share() > 0.67 {
		t.Fatalf("latest wave %+v", w)
	}
	if w := waves[1]; w.Accounts != 3 || w.Share() != 1 || !w.EndedAt.Equal(at(26, 8, 23)) {
		t.Fatalf("earlier wave %+v", w)
	}
	// With a single account there is nobody to compare it with.
	if alone := Waves([]Refill{{"a", at(24, 8, 22), due}}, 1); len(alone) != 1 {
		t.Fatalf("a tenant with one account sees %d waves, want 1", len(alone))
	}
}
