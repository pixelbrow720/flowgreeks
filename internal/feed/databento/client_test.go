package databento

import (
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"

	"flowgreeks/internal/feed"
)

func TestNewRequiresAPIKey(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error when APIKey is empty")
	}
}

func TestNewDefaultsBufferSize(t *testing.T) {
	c, err := New(Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if cap(c.ticks) != defaultBufferSize {
		t.Fatalf("ticks cap = %d, want %d", cap(c.ticks), defaultBufferSize)
	}
}

func TestClientImplementsFeed(t *testing.T) {
	var _ feed.Feed = (*Client)(nil)
}

func TestClientChannels(t *testing.T) {
	c, err := New(Config{APIKey: "k", BufferSize: 4})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.Ticks() == nil {
		t.Fatal("Ticks returned nil")
	}
	if c.Errors() == nil {
		t.Fatal("Errors returned nil")
	}

	// pushTick should land on the channel non-blockingly.
	want := feed.Tick{Symbol: feed.SymbolSPX, TickType: feed.TickTypeQuote}
	c.pushTick(want)
	got := <-c.Ticks()
	if got != want {
		t.Fatalf("Ticks got %+v, want %+v", got, want)
	}

	// pushErr should land on the err channel.
	c.pushErr(errSentinel{})
	if err := <-c.Errors(); err == nil {
		t.Fatal("expected non-nil error from Errors")
	}
}

type errSentinel struct{}

func (errSentinel) Error() string { return "sentinel" }

func TestParseOPRASymbolSPXW(t *testing.T) {
	// 6 chars (space-padded) + YYMMDD + side + 8-digit strike (×1000)
	m, ok := parseOPRASymbol("SPXW  250620C05810000")
	if !ok {
		t.Fatal("parseOPRASymbol failed")
	}
	if m.Symbol != feed.SymbolSPX {
		t.Errorf("Symbol = %v, want SPX", m.Symbol)
	}
	if m.AssetClass != feed.AssetClassOption {
		t.Errorf("AssetClass = %v, want Option", m.AssetClass)
	}
	if m.Expiry != 20250620 {
		t.Errorf("Expiry = %d, want 20250620", m.Expiry)
	}
	if m.Side != feed.SideCall {
		t.Errorf("Side = %v, want Call", m.Side)
	}
	if m.Strike != 5810000 {
		t.Errorf("Strike = %d, want 5810000", m.Strike)
	}
}

func TestParseOPRASymbolNDXP(t *testing.T) {
	m, ok := parseOPRASymbol("NDXP  260925P15000000")
	if !ok {
		t.Fatal("parseOPRASymbol failed")
	}
	if m.Symbol != feed.SymbolNDX {
		t.Errorf("Symbol = %v, want NDX", m.Symbol)
	}
	if m.Side != feed.SidePut {
		t.Errorf("Side = %v, want Put", m.Side)
	}
	if m.Expiry != 20260925 {
		t.Errorf("Expiry = %d, want 20260925", m.Expiry)
	}
}

func TestParseOPRASymbolUnknownRoot(t *testing.T) {
	if _, ok := parseOPRASymbol("AAPL  250620C00200000"); ok {
		t.Fatal("expected ok=false for AAPL")
	}
}

func TestParseFutureSymbol(t *testing.T) {
	m, ok := parseFutureSymbol("ESM6")
	if !ok {
		t.Fatal("parseFutureSymbol failed")
	}
	if m.Symbol != feed.SymbolSPX {
		t.Errorf("Symbol = %v, want SPX", m.Symbol)
	}
	if m.AssetClass != feed.AssetClassFuture {
		t.Errorf("AssetClass = %v, want Future", m.AssetClass)
	}
	if got := feed.DecodeFuturesContract(m.Future); got != "ESM6" {
		t.Errorf("Future = %q, want ESM6", got)
	}
}

func TestVendorSymbols(t *testing.T) {
	cases := []struct {
		ds   feed.Dataset
		sym  feed.Symbol
		want []string
	}{
		{feed.DatasetOPRAPillar, feed.SymbolSPX, []string{"SPX.OPT", "SPXW.OPT"}},
		{feed.DatasetOPRAPillar, feed.SymbolNDX, []string{"NDX.OPT", "NDXP.OPT"}},
		{feed.DatasetCMEGlobex, feed.SymbolSPX, []string{"ES.FUT"}},
		{feed.DatasetCMEGlobex, feed.SymbolNDX, []string{"NQ.FUT"}},
	}
	for _, tc := range cases {
		got, err := vendorSymbols(tc.ds, tc.sym)
		if err != nil {
			t.Errorf("%s/%s: %v", tc.ds, tc.sym, err)
			continue
		}
		if !equalStrings(got, tc.want) {
			t.Errorf("%s/%s: got %v, want %v", tc.ds, tc.sym, got, tc.want)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestConvertMbp1ToTick(t *testing.T) {
	meta := instrumentMeta{
		Symbol:     feed.SymbolSPX,
		AssetClass: feed.AssetClassOption,
		Expiry:     20250620,
		Strike:     5810000,
		Side:       feed.SideCall,
	}
	msg := &dbn.Mbp1Msg{
		Header: dbn.RHeader{
			TsEvent:      1_700_000_000_000_000_000,
			InstrumentID: 12345,
			PublisherID:  2,
		},
		Level: dbn.BidAskPair{
			BidPx: 5_120_000_000, // 5.12 in fixed9
			AskPx: 5_130_000_000, // 5.13
			BidSz: 10,
			AskSz: 12,
		},
	}

	const tsRecv uint64 = 1_700_000_000_000_001_000
	var got feed.Tick
	convertMbp1(&got, msg, meta, tsRecv)

	if got.TickType != feed.TickTypeQuote {
		t.Errorf("TickType = %v, want Quote", got.TickType)
	}
	if got.Symbol != feed.SymbolSPX {
		t.Errorf("Symbol = %v, want SPX", got.Symbol)
	}
	if got.AssetClass != feed.AssetClassOption {
		t.Errorf("AssetClass = %v, want Option", got.AssetClass)
	}
	if got.Expiry != 20250620 {
		t.Errorf("Expiry = %d", got.Expiry)
	}
	if got.Strike != 5810000 {
		t.Errorf("Strike = %d", got.Strike)
	}
	if got.Side != feed.SideCall {
		t.Errorf("Side = %v", got.Side)
	}
	if got.Bid != 5.12 {
		t.Errorf("Bid = %v, want 5.12", got.Bid)
	}
	if got.Ask != 5.13 {
		t.Errorf("Ask = %v, want 5.13", got.Ask)
	}
	if got.BidSize != 10 || got.AskSize != 12 {
		t.Errorf("Sizes = %d/%d, want 10/12", got.BidSize, got.AskSize)
	}
	if got.TsEvent != msg.Header.TsEvent {
		t.Errorf("TsEvent = %d", got.TsEvent)
	}
	if got.TsRecv != tsRecv {
		t.Errorf("TsRecv = %d", got.TsRecv)
	}
	if got.InstrumentID != 12345 {
		t.Errorf("InstrumentID = %d", got.InstrumentID)
	}
}

func TestConvertTradeToTick(t *testing.T) {
	meta := instrumentMeta{
		Symbol:     feed.SymbolSPX,
		AssetClass: feed.AssetClassOption,
		Expiry:     20250620,
		Strike:     5810000,
		Side:       feed.SidePut,
	}
	msg := &dbn.Mbp0Msg{
		Header: dbn.RHeader{
			TsEvent:      1_700_000_000_000_000_000,
			InstrumentID: 99,
		},
		Price: 4_250_000_000, // 4.25
		Size:  7,
	}
	var got feed.Tick
	convertTrade(&got, msg, meta, 12345)

	if got.TickType != feed.TickTypeTrade {
		t.Errorf("TickType = %v, want Trade", got.TickType)
	}
	if got.Aggressor != feed.AggressorUnknown {
		t.Errorf("Aggressor = %v, want Unknown", got.Aggressor)
	}
	if got.Price != 4.25 {
		t.Errorf("Price = %v, want 4.25", got.Price)
	}
	if got.Size != 7 {
		t.Errorf("Size = %d, want 7", got.Size)
	}
	if got.Side != feed.SidePut {
		t.Errorf("Side = %v, want Put", got.Side)
	}
}

func TestConvertTradeFutures(t *testing.T) {
	meta := instrumentMeta{
		Symbol:     feed.SymbolSPX,
		AssetClass: feed.AssetClassFuture,
		Future:     feed.EncodeFuturesContract("ESM6"),
	}
	msg := &dbn.Mbp0Msg{
		Header: dbn.RHeader{TsEvent: 1, InstrumentID: 1},
		Price:  5_800_000_000_000, // 5800.00
		Size:   1,
	}
	var got feed.Tick
	convertTrade(&got, msg, meta, 2)

	if got.AssetClass != feed.AssetClassFuture {
		t.Errorf("AssetClass = %v", got.AssetClass)
	}
	if feed.DecodeFuturesContract(got.FuturesContract) != "ESM6" {
		t.Errorf("Future = %q", feed.DecodeFuturesContract(got.FuturesContract))
	}
	if got.Price != 5800.0 {
		t.Errorf("Price = %v, want 5800", got.Price)
	}
}
