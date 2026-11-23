package rcsignal

import "math"

type row map[string]float64
type sides [2]row

// get は未公表列をNaNにし、ゼロの特徴と区別します。
//
// 引数: name(string)は研究の列名。返り値: float64は当時値またはNaN。
func (r row) get(name string) float64 {
	if v, ok := r[name]; ok {
		return v
	}
	return math.NaN()
}

type point struct{ at, value float64 }
type localState struct {
	history []point
	armed   float64
}
type policy struct {
	prev      [3]int
	last      float64
	published bool
	local     [2]localState
	fallback  fallbackState
	waiting   *pending
}
type acceptance struct {
	first, previous, price, vol float64
	n                           int
}
type pending struct {
	sign                                             int
	start, atr, width, reverseLevel, initial, retest float64
	source                                           row
	reverse, follow                                  acceptance
}

// direction は両側の同時成立を競合待機にします。
//
// 引数: buy/sell(bool)。返り値: intは買い1、売り−1、静観0。
func direction(buy, sell bool) int {
	if buy == sell {
		return 0
	}
	if buy {
		return 1
	}
	return -1
}

// moveSetup は旧MP0057の押し方向・過熱上限・量を判定します。
//
// 引数: r(row)は実側特徴。返り値: boolは適格性です。
func moveSetup(r row) bool {
	g := r.get
	return g("q0_spread_points") > 0 && g("q0_spread_points") <= 10 && math.Abs(g("q0_last_minus_m1_close_atr5_to_side")) <= 1 &&
		g("m5_hist_atr_to_side") >= .1 && g("m15_hist_to_side") > 0 && g("m5_hist_delta_to_side") >= 0 && g("m5_rsi_center_to_side") >= 0 && g("m5_rsi_center_to_side") <= 25 && g("m5_rsi_delta_to_side") > 0 && g("m15_adx") >= 25 && g("m15_adx_delta") >= 0 && g("m1_volume_relative_prior3") >= .75
}

// breakout は旧BO0065の突破側を判定します。実注文はこの方向を反転します。
//
// 引数: r(row)は突破側特徴。返り値: boolは適格性です。
func breakout(r row) bool {
	g := r.get
	return g("q0_spread_points") > 0 && g("q0_spread_points") <= 10 && math.Abs(g("q0_last_minus_m1_close_atr5_to_side")) <= 1 &&
		g("q0_last_minus_prior3_forward_edge_atr5_to_side") > .25 && g("m5_body_ratio_to_side") >= .4 && g("m5_hist_delta_to_side") > 0 && g("m5_rsi_delta_to_side") > 0 && g("m5_rsi_center_to_side") <= 15 && g("m1_volume_relative_prior3") >= 1
}

// crossover は局所補完VLCの直前5分だけを使ってEMA8回復イベントを追います。
//
// 引数: at/value(float64)は判断秒と側別の価格対EMA8。返り値: boolは現在有効な回復です。
func (l *localState) crossover(at, value float64) bool {
	past := l.history
	for len(past) > 0 && past[0].at < at-300 {
		past = past[1:]
	}
	known := len(past) >= 3 && at-past[0].at >= 240 && finite(value)
	minimum := math.Inf(1)
	distinct := 0
	for j, p := range past {
		minimum = math.Min(minimum, p.value)
		if j == 0 || p.at != past[j-1].at {
			distinct++
		}
	}
	known = known && finite(minimum) && distinct >= 3
	if !known || value < 0 || at-l.armed > 300 {
		l.armed = 0
	}
	if known && past[len(past)-1].value <= 0 && value > 0 && minimum <= 0 {
		l.armed = at
	}
	l.history = append(past, point{at, value})
	return l.armed != 0
}

// localSetup は当場での15分MACD増分初回公表前だけ、短期の回復を判定します。
//
// 引数: r(row)、event(bool)はEMA8回復。返り値: boolはVLC0003の成立。
func localSetup(r row, event bool) bool {
	g := r.get
	hist, rsi := g("m5_hist_delta_to_side"), g("m5_rsi_delta_to_side")
	ema, gap, di := g("m5_ema21_delta_to_side"), g("m5_gap_to_side"), g("m5_di_difference_to_side")
	live := g("m1_body_reclaim_atr5_to_side") + g("q0_last_minus_m1_close_atr5_to_side")
	structure := g("m1_body_ratio_to_side") > 0 && g("m1_close_delta_atr5_to_side") >= 0 || live > 0 && g("m5_body_ratio_to_side") > 0
	return g("q0_spread_points") > 0 && g("q0_spread_points") <= 20 && math.Abs(g("q0_last_minus_m1_close_atr5_to_side")) <= 1 &&
		g("q0_entry_minus_ema8_atr5_to_side") >= -2 && g("q0_entry_minus_ema8_atr5_to_side") <= 1.5 && g("m1_tr_atr5_ratio") <= 2 && g("m5_tr_previous_atr_ratio") <= 3.5 &&
		finite(hist, rsi) && math.Abs(rsi) <= 12 && (hist > 0 || rsi > 0) && (structure || event) && finite(ema, gap, di) && (ema > 0 || gap > 0 || di > 0) && g("m5_rsi_center_to_side") >= -10 && g("m5_rsi_center_to_side") <= 30
}

// momentum は5分MACDとRSIの増分の向きを調べます。
//
// 引数: r(row)は実側の特徴。返り値: boolは両非負かつ一方が正。
func momentum(r row) bool {
	a, b := r.get("m5_hist_delta_to_side"), r.get("m5_rsi_delta_to_side")
	return a >= 0 && b >= 0 && (a > 0 || b > 0)
}

// structure は直近1分の実体と現在価格で回復を確認します。
//
// 引数: r(row)。返り値: boolは三つの必要条件の成立。
func structure(r row) bool {
	return r.get("m1_body_ratio_to_side") > 0 && r.get("m1_close_delta_atr5_to_side") > 0 && r.get("m1_body_reclaim_atr5_to_side")+r.get("q0_last_minus_m1_close_atr5_to_side") > 0
}

// longAlign は15分または30分のEMA21・DIの同側一致を判定します。
//
// 引数: r(row)。返り値: boolは既知の一致が一つ以上あれば真。
func longAlign(r row) bool {
	return r.get("m15_ema21_delta_to_side") > 0 && r.get("m15_di_difference_to_side") > 0 || r.get("m30_ema21_delta_to_side") > 0 && r.get("m30_di_difference_to_side") > 0
}

// quality はC120確認時の取得位置と値幅の適格性を調べます。
//
// 引数: r(row)、normal(bool)は正常気配。返り値: boolは全必要列の成立。
func quality(r row, normal bool) bool {
	g := r.get
	return normal && g("m5_atr") > 0 && g("q0_spread_points") > 0 && g("q0_spread_points") <= 20 && math.Abs(g("q0_last_minus_m1_close_atr5_to_side")) <= 1 && g("q0_entry_minus_ema8_atr5_to_side") >= -.5 && g("q0_entry_minus_ema8_atr5_to_side") <= 1.5 && g("m1_tr_atr5_ratio") <= 2.5 && g("m5_tr_previous_atr_ratio") <= 4
}

// mature は価格受容の継続を更新し、現在価格におけるC120を返します。
//
// 引数: q(Quote)、r(row)、sign(int)、level/atr(float64)は固定した基準。
// 返り値: boolは3観測・120秒・量・0.1ATR順行がそろった時だけ真。
func (a *acceptance) mature(q Quote, r row, sign int, level, atr float64) bool {
	vol := r.get("m1_volume_relative_prior3")
	dist := float64(sign) * (q.Last - level) / atr
	if !finite(vol) || q.Bid <= 0 || !(q.Ask > q.Bid) || vol < .5 || dist < -.1 {
		*a = acceptance{}
		return false
	}
	if a.n > 0 && q.Time-a.previous > 90 {
		*a = acceptance{}
	}
	if a.n == 0 {
		if dist < 0 {
			return false
		}
		*a = acceptance{first: q.Time, previous: q.Time, price: q.Last, n: 1, vol: vol}
	} else if q.Time > a.previous {
		a.n++
		a.vol += vol
		a.previous = q.Time
	}
	return a.n >= 3 && q.Time-a.first >= 120 && a.vol/float64(a.n) >= .75 && dist >= .1 && float64(sign)*(q.Last-a.price)/atr >= .1
}

// guarded は195_05のR1保留とC120の反発・順行切替を処理します。
//
// 引数: result(Signal)、v(sides)、q(Quote)は旧幹の要求と当時観測。返り値: Signalは確認済みの要求。
func (p *policy) guarded(result Signal, v sides, q Quote) Signal {
	normal := q.Bid > 0 && q.Ask > q.Bid
	if p.waiting != nil && q.Time-p.waiting.start > 1800 {
		p.waiting = nil
	}
	if result.MainSide != 0 {
		sign := result.MainSide
		source := v[(1+sign)/2]
		atr := source.get("m5_atr")
		if !(normal && source.get("m5_ema21_delta_to_side") > 0 && source.get("m5_di_difference_to_side") > 0 && momentum(source) && longAlign(source) && structure(source) && atr > 0) {
			p.waiting = nil
			return result
		}
		if p.waiting == nil || p.waiting.sign != sign {
			level := q.Last
			pos, sd := source.get("q0_entry_minus_bbmean_sigma_to_side"), source.get("bb15_sigma")
			if pos >= 1 && sd > 0 {
				entry := q.Ask
				if sign == 1 {
					entry = q.Bid
				}
				level = entry + float64(sign)*(pos-1)*sd
			}
			p.waiting = &pending{sign: sign, start: q.Time, atr: atr, width: result.MainWidth, reverseLevel: level, initial: q.Last, source: source}
		}
		result = Signal{}
	}
	s := p.waiting
	if s == nil || q.Time <= s.start {
		return result
	}
	result.FallbackSide = 0
	result.FallbackWidth = 0
	side, source := v[(1-s.sign)/2], v[(1+s.sign)/2]
	seed := s.source
	reverse := s.reverse.mature(q, side, s.sign, s.reverseLevel, s.atr) && quality(side, normal) && momentum(side) && structure(side) &&
		finite(source.get("m5_hist_delta_to_side"), seed.get("m5_hist_delta_to_side"), source.get("m5_ema21_delta_to_side"), seed.get("m5_ema21_delta_to_side")) &&
		source.get("m5_di_difference_to_side") < seed.get("m5_di_difference_to_side") &&
		(source.get("m5_hist_delta_to_side") < seed.get("m5_hist_delta_to_side") || source.get("m5_ema21_delta_to_side") < seed.get("m5_ema21_delta_to_side"))
	for _, key := range []string{"m5_gap_to_side", "m15_gap_to_side", "m15_ema21_delta_to_side"} {
		reverse = reverse && source.get(key) <= seed.get(key)
	}
	follow := false
	if s.retest == 0 && normal && math.Abs((q.Last-s.initial)/s.atr) <= .2 {
		s.retest = q.Time
	}
	if s.retest != 0 && q.Time > s.retest {
		follow = s.follow.mature(q, source, -s.sign, s.initial, s.atr) && source.get("m5_ema21_delta_to_side") > 0 && source.get("m5_di_difference_to_side") > 0 && source.get("m5_gap_to_side") > 0 && longAlign(source) && momentum(source) && structure(source) && quality(source, normal) &&
			finite(seed.get("m5_di_difference_to_side"), seed.get("m5_gap_to_side")) &&
			(source.get("m5_di_difference_to_side") >= seed.get("m5_di_difference_to_side") || source.get("m5_gap_to_side") >= seed.get("m5_gap_to_side"))
	}
	if reverse != follow {
		result.MainSide = s.sign
		if follow {
			result.MainSide = -s.sign
		}
		result.MainWidth = s.width
		p.waiting = nil
	}
	return result
}

// step は旧幹のEDGE、局所補完、R1受容及び初参加用の技術方向を合成します。
//
// 引数: v(sides)、q(Quote)、start(float64)は両側100列・判断板・開始秒。
// 返り値: Signalは当時発表された方向と注文幅です。保有状態・将来価格は入力しません。
func (p *policy) step(v sides, q Quote, start float64) Signal {
	if q.Time-p.last > 180 {
		p.prev = [3]int{}
		p.local = [2]localState{}
		p.waiting = nil
	}
	p.last = q.Time
	p.published = p.published || finite(v[0].get("m15_hist_delta_to_side")) || finite(v[1].get("m15_hist_delta_to_side"))
	var flags [2]bool
	for i, r := range v {
		event := p.local[i].crossover(q.Time, r.get("m5_price_ema8_atr_to_side"))
		flags[i] = !p.published && localSetup(r, event)
	}
	d := [3]int{-direction(breakout(v[0]), breakout(v[1])), direction(moveSetup(v[0]), moveSetup(v[1])), direction(flags[0], flags[1])}
	for i, side := range d {
		if p.prev[i] == side {
			d[i] = 0
		}
		p.prev[i] = side
	}
	result := Signal{}
	fallback := p.fallback.step(v, q.Time, start)
	conflict := d[0]*d[1] < 0
	if !conflict {
		if d[0] != 0 {
			result.MainSide, result.MainWidth = d[0], 350
		} else if d[1] != 0 {
			result.MainSide, result.MainWidth = d[1], 150
		}
		if fallback != 0 && q.Time >= start+2700 {
			result.FallbackSide, result.FallbackWidth = fallback, 200
		}
	}
	if result.MainSide == 0 && d[2] != 0 {
		result.MainSide, result.MainWidth = d[2], 400
		if p.waiting != nil {
			p.waiting.reverse = acceptance{}
			p.waiting.follow = acceptance{}
		}
		return result
	}
	return p.guarded(result, v, q)
}
