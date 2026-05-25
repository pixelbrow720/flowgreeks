package dealer

import (
	"flowgreeks/internal/feed"
)

// maxClassifierStrikes caps the per-strike last-trade-price map. Once the
// cap is reached we reset the map; expired contracts age out at day
// rollover anyway and the reset is cheap relative to the steady-state
// hot-path cost.
const maxClassifierStrikes = 10000

// strikeKey identifies a (symbol, expiry, strike, side) tuple. Used by
// both Classifier and PositionTracker. Fixed-size, no pointers — cheap to
// hash.
type strikeKey struct {
	Symbol feed.Symbol
	Side   feed.Side
	Expiry uint32
	Strike uint32
}

// Classifier implements Lee-Ready trade aggressor classification per
// docs/COMPUTE_MODEL.md §3. State: last trade price per strike, used as
// tick-test fallback when a print lands exactly at the mid.
//
// Concurrency: single-threaded by design. The compute service drives the
// classifier from one event loop. If that invariant changes, wrap calls
// in a mutex at the call site rather than paying the cost on every Tick.
type Classifier struct {
	last map[strikeKey]float64
}

// NewClassifier returns an empty Classifier.
func NewClassifier() *Classifier {
	return &Classifier{last: make(map[strikeKey]float64, 1024)}
}

// Classify returns the aggressor side for a trade tick following the
// Lee-Ready rules. Non-trade ticks, non-option ticks, and ticks with
// missing or crossed quotes return AggressorUnknown without touching
// state. State is updated with the trade price after classification so
// subsequent mid-trade ticks can use the tick-test fallback.
func (c *Classifier) Classify(t feed.Tick) feed.Aggressor {
	if t.TickType != feed.TickTypeTrade || t.AssetClass != feed.AssetClassOption {
		return feed.AggressorUnknown
	}
	if t.Bid <= 0 || t.Ask <= 0 || t.Ask < t.Bid {
		return feed.AggressorUnknown
	}

	k := strikeKey{Symbol: t.Symbol, Side: t.Side, Expiry: t.Expiry, Strike: t.Strike}
	mid := (t.Bid + t.Ask) * 0.5

	var ag feed.Aggressor
	switch {
	case t.Price >= t.Ask:
		ag = feed.AggressorBuy
	case t.Price <= t.Bid:
		ag = feed.AggressorSell
	case t.Price > mid:
		ag = feed.AggressorBuy
	case t.Price < mid:
		ag = feed.AggressorSell
	default:
		last, ok := c.last[k]
		switch {
		case !ok:
			ag = feed.AggressorUnknown
		case last < t.Price:
			ag = feed.AggressorBuy
		case last > t.Price:
			ag = feed.AggressorSell
		default:
			ag = feed.AggressorUnknown
		}
	}

	if len(c.last) >= maxClassifierStrikes {
		c.last = make(map[strikeKey]float64, maxClassifierStrikes)
	}
	c.last[k] = t.Price
	return ag
}
