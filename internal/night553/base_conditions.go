package night553

import (
	"math"
	"time"
)

// atLevel は10段の正常な板から固定価格の数量を求めます。
//
// 引数は価格price（float64）。返り値は買・売の表示量と観測可能性（float64、bool）。
func (r *baseBook) atLevel(price float64) (float64, float64, bool) {
	if r.buys[0].Price >= r.sells[0].Price || price < r.buys[9].Price || price > r.sells[9].Price {
		return 0, 0, false
	}
	var buy, sell float64
	for i := range r.buys {
		b, a := r.buys[i], r.sells[i]
		if !(b.Price > 0 && a.Price > 0 && b.Qty >= 0 && a.Qty >= 0) || math.IsInf(b.Qty, 0) || math.IsInf(a.Qty, 0) || math.IsInf(a.Price, 0) || math.IsInf(b.Price, 0) {
			return 0, 0, false
		}
		if i > 0 && (b.Price >= r.buys[i-1].Price || a.Price <= r.sells[i-1].Price) {
			return 0, 0, false
		}
		if b.Price == price {
			buy = b.Qty
		}
		if a.Price == price {
			sell = a.Qty
		}
	}
	return buy, sell, true
}

// revisit は突破直後に同価格を再訪し、別の足と正→ゼロ→正の板で実側を確認します。
//
// 引数は遅延通知時刻at（time.Time）・直前に終了した分m（int）。返り値は売買方向int。
func (b *Base) revisit(at time.Time, m int) int {
	bars := b.bars[NK225]
	side, hi, lo := breakout(bars, m-2)
	if side == 0 {
		return 0
	}
	if _, ok := bars[m-1]; !ok {
		return 0
	}
	c, ok := bars[m]
	if !ok || c.High == c.Low {
		return 0
	}
	wall, opposite := hi, lo
	if side < 0 {
		wall, opposite = lo, hi
	}
	if c.Close == wall || (c.Close-opposite)*float64(side) < 0 {
		return 0
	}
	direction := baseSign(c.Close - wall)
	if (c.Close-c.Open)*float64(direction) <= 0 || (c.Close-(c.High+c.Low)/2)*float64(direction) < 0 {
		return 0
	}
	// ----------------------------------------
	cut := at.Unix()
	prev := cut - 120
	const (
		unseen = iota
		visible
		disappeared
		restored
	)
	state := unseen
	touched := false
	for sec := cut - 120; sec < cut; sec++ {
		r := &b.depth[sec%int64(len(b.depth))]
		if r.at != sec {
			continue
		}
		if r.last == wall && sec < cut-60 {
			touched = true
		}
		buy, sell, ok := r.atLevel(wall)
		if sec-prev > 10 || !ok {
			state = unseen
		}
		prev = sec
		if !ok {
			continue
		}
		q := buy
		if direction < 0 {
			q = sell
		}
		if q > 0 {
			if state == unseen {
				state = visible
			} else if state == disappeared {
				state = restored
			}
		} else if state != unseen {
			state = disappeared
		}
	}
	if !touched || cut-1-prev > 10 || state != restored {
		return 0
	}
	return direction
}

// openingChange は17時の始値と米寄付き直前終値を取得します。
//
// 引数は銘柄p（Instrument）。返り値は開始・終端価格、変化の符号（float64、int）。
func (b *Base) openingChange(p Instrument) (float64, float64, int) {
	first, ok := b.bars[p][0]
	if !ok {
		return 0, 0, 0
	}
	m := int(b.us.Sub(b.start) / time.Minute)
	last, ok := b.bars[p][m-1]
	if !ok {
		return 0, 0, 0
	}
	return first.Open, last.Close, baseSign(last.Close - first.Open)
}

// openSignals は寄付き端点と出来高・加重典型価格から342/370と432を得ます。
//
// 引数は寄付き最初の正常気配atと銘柄p。返り値は既存通知と追加432通知（Signal）。
func (b *Base) openSignals(at time.Time, p Instrument) (Signal, Signal) {
	var core, extra Signal
	m := int(b.us.Sub(b.start) / time.Minute)
	first, last, side := b.openingChange(p)
	move := math.Abs(last - first)
	if side == 0 || 200*move < first {
		return core, extra
	}
	bars := b.bars[p]
	if p == NK225 {
		if 100*move >= first {
			core = Signal{At: at, Product: p, Source: largeOpen, Priority: 3, Side: side}
		} else if mid, ok := bars[m-31]; ok && float64(side)*(mid.Close-first) > 0 && float64(side)*(last-mid.Close) < 0 {
			core = Signal{At: at, Product: p, Source: mediumOpen, Priority: 3, Side: -side}
		}
	}
	rows := window(bars, m-30, m)
	if len(rows) == 0 {
		return core, extra
	}
	var earlier, later, residual float64
	for i, c := range rows {
		if !c.VolumeComplete || c.Volume <= 0 {
			return core, extra
		}
		if i < 15 {
			earlier += c.Volume
			continue
		}
		later += c.Volume
		residual += ((last - c.High) + (last - c.Low) + (last - c.Close)) * c.Volume
	}
	if later > earlier && float64(side)*residual < 0 {
		side = -side
	}
	return core, Signal{At: at, Product: p, Side: side, Source: "米寄り432単純IFD", Priority: 9}
}

// confirmOpen は米寄付き前の両指数の方向と寄付き後5分の価格・出来高を照合します。
//
// 引数なし。返り値は308の方向intで、条件不足なら0です。
func (b *Base) confirmOpen() int {
	_, _, side := b.openingChange(NK225)
	_, _, peer := b.openingChange(TOPIX)
	if side == 0 || side != peer {
		return 0
	}
	m := int(b.us.Sub(b.start) / time.Minute)
	rows := window(b.bars[NK225], m-5, m+5)
	if len(rows) != 10 {
		return 0
	}
	var before, after float64
	for i, c := range rows {
		if !c.VolumeComplete {
			return 0
		}
		if i < 5 {
			before += c.Volume
		} else {
			after += c.Volume
		}
	}
	if after <= 0 || after < before {
		return 0
	}
	hi, lo := priceRange(rows[5:])
	end := rows[9].Close
	for _, v := range []float64{(hi + lo) / 2, rows[4].Close, rows[5].Open} {
		if float64(side)*(end-v) <= 0 {
			return 0
		}
	}
	return side
}

// veto は米寄りからの出来高加重価格と直近前後5分の高安がともに逆かを調べます。
//
// 引数は判定時at（time.Time）と発注側side（int）。返り値は試行438見送りの有無（bool）。
func (b *Base) veto(at time.Time, side int) bool {
	if b.us.IsZero() || at.Before(b.us.Add(10*time.Minute)) {
		return false
	}
	m, end := int(b.us.Sub(b.start)/time.Minute), int(at.Sub(b.start)/time.Minute)
	rows := window(b.bars[NK225], m, end)
	if len(rows) < 10 {
		return false
	}
	prevH, prevL := priceRange(rows[len(rows)-10 : len(rows)-5])
	nextH, nextL := priceRange(rows[len(rows)-5:])
	if float64(side)*(nextH-prevH) >= 0 || float64(side)*(nextL-prevL) >= 0 {
		return false
	}
	last := rows[len(rows)-1].Close
	var residual float64
	for _, c := range rows {
		if !c.VolumeComplete || c.Volume <= 0 {
			return false
		}
		residual += ((last - c.High) + (last - c.Low) + (last - c.Close)) * c.Volume
	}
	return float64(side)*residual < 0
}
