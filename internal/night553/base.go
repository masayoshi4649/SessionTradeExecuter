package night553

import (
	"math"
	"sort"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
)

// Base は当夜の確定1分足と板を受け、試行438から継承する入口を生成します。
type Base struct {
	start, us time.Time
	bars      map[Instrument]map[int]controller.Candle
	openQuote map[Instrument]time.Time
	nextBook  int64
	depth     [181]baseBook
	mps       map[int64][]Signal
}

type baseBook struct {
	at          int64
	last        float64
	buys, sells [10]controller.Level
}

// NewBase は当夜だけの入口状態を作ります。
//
// 引数は大阪開始start、NY現物寄付きusOpen（time.Time、休場はゼロ）。返り値は *Base。
func NewBase(start, usOpen time.Time) *Base {
	return &Base{start: start, us: usOpen, bars: map[Instrument]map[int]controller.Candle{NK225: {}, TOPIX: {}},
		openQuote: map[Instrument]time.Time{}, mps: map[int64][]Signal{}}
}

// AddMinute は時刻整合のある確定1分足のみを対応する分へ登録します。
//
// 引数はproduct（Instrument）とbar（controller.Candle）。返り値なし。
func (b *Base) AddMinute(product Instrument, bar controller.Candle) {
	minutes := b.bars[product]
	offset := bar.Time.Sub(b.start)
	if minutes == nil || !bar.Closed || offset < 0 || offset >= 13*time.Hour || offset%time.Minute != 0 ||
		!(bar.Low > 0 && bar.Low <= math.Min(bar.Open, bar.Close) && math.Max(bar.Open, bar.Close) <= bar.High && !math.IsInf(bar.High, 0)) {
		return
	}
	if !(bar.Volume >= 0) || math.IsInf(bar.Volume, 0) {
		bar.VolumeComplete = false
	}
	minutes[int(offset/time.Minute)] = bar
}

// ObserveBook は寄付きの初回正常気配と各日経価格秒の最初の物理行を残します。
//
// 引数はq（Quote）、原板raw（controller.Board）。返り値なし。
func (b *Base) ObserveBook(q Quote, raw controller.Board) {
	if q.At.Before(b.start) || !q.At.Before(b.start.Add(13*time.Hour)) {
		return
	}
	t := q.At.Truncate(time.Second)
	if !b.us.IsZero() && !t.Before(b.us) && !t.After(b.us.Add(30*time.Second)) &&
		b.openQuote[q.Product].IsZero() && q.Bid > 0 && q.Ask > q.Bid {
		b.openQuote[q.Product] = t
	}
	if q.Product != NK225 || t.Unix() < b.nextBook {
		return
	}
	b.nextBook = t.Unix() + 1
	b.depth[t.Unix()%int64(len(b.depth))] = baseBook{at: t.Unix(), last: raw.CurrentPrice,
		buys:  [10]controller.Level{raw.Buy1, raw.Buy2, raw.Buy3, raw.Buy4, raw.Buy5, raw.Buy6, raw.Buy7, raw.Buy8, raw.Buy9, raw.Buy10},
		sells: [10]controller.Level{raw.Sell1, raw.Sell2, raw.Sell3, raw.Sell4, raw.Sell5, raw.Sell6, raw.Sell7, raw.Sell8, raw.Sell9, raw.Sell10}}
}

// AddMP は元315が空いていた物理行のMPを符号反転して保持します。
//
// 引数は時刻at（time.Time）、元方向originalと原行line（int）。返り値なし。
func (b *Base) AddMP(at time.Time, original, line int) {
	if (original != 1 && original != -1) || at.Before(b.start.Add(20*time.Minute)) || !at.Before(b.start.Add(13*time.Hour-16*time.Minute)) {
		return
	}
	s := Signal{At: at.Truncate(time.Second), Product: NK225, Side: -original, Source: "反転MP320", Priority: 2, Rank: line}
	b.mps[s.At.Unix()] = append(b.mps[s.At.Unix()], s)
}

// baseSign は二つの価格を比較します。
//
// 引数は差v（float64）。返り値は方向（int）。
func baseSign(v float64) int {
	if v > 0 {
		return 1
	}
	if v < 0 {
		return -1
	}
	return 0
}

// priceRange は足群の最高・最低を求めます。
//
// 引数はbars（[]controller.Candle）。返り値は高値・安値（float64）。
func priceRange(bars []controller.Candle) (float64, float64) {
	hi, lo := bars[0].High, bars[0].Low
	for _, c := range bars[1:] {
		hi = math.Max(hi, c.High)
		lo = math.Min(lo, c.Low)
	}
	return hi, lo
}

// window は終端を含まない連続分足を返します。
//
// 引数は足索引bars、始終分first・end（int）。返り値は足列。欠測時はnil。
func window(bars map[int]controller.Candle, first, end int) []controller.Candle {
	if first < 0 || first >= end {
		return nil
	}
	rows := make([]controller.Candle, 0, end-first)
	for i := first; i < end; i++ {
		c, ok := bars[i]
		if !ok {
			return nil
		}
		rows = append(rows, c)
	}
	return rows
}

// breakout は20本の背景、直近10本の帯と出来高、突破足の実体を照合します。
//
// 引数は足索引bars・突破足分m。返り値は突破方向int、旧帯高安float64。
func breakout(bars map[int]controller.Candle, m int) (int, float64, float64) {
	rows := window(bars, m-20, m+1)
	if len(rows) == 0 {
		return 0, 0, 0
	}
	end := rows[20]
	if !end.VolumeComplete || end.High == end.Low {
		return 0, 0, 0
	}
	prior := rows[10:20]
	vol := make([]float64, 10)
	var slope float64
	for i, c := range prior {
		if !c.VolumeComplete {
			return 0, 0, 0
		}
		vol[i] = c.Volume
		slope += c.Close - rows[i].Close
	}
	sort.Float64s(vol)
	hi, lo := priceRange(prior)
	if end.Volume < (vol[4]+vol[5])/2 {
		return 0, hi, lo
	}
	if slope > 0 && end.Close > hi && end.Close > end.Open && (end.Close-end.Low)/(end.High-end.Low) >= 0.7 {
		return 1, hi, lo
	}
	if slope < 0 && end.Close < lo && end.Close < end.Open && (end.High-end.Close)/(end.High-end.Low) >= 0.7 {
		return -1, hi, lo
	}
	return 0, hi, lo
}

// supportsBreak は突破前の13終値から両端の変化を12分の総変動と比較します。
//
// 引数は足索引bars、突破足分mと方向side（int）。返り値は効率0.25以上か（bool）。
func supportsBreak(bars map[int]controller.Candle, m, side int) bool {
	rows := window(bars, m-13, m)
	if len(rows) == 0 {
		return false
	}
	var total float64
	for i := 1; i < len(rows); i++ {
		total += math.Abs(rows[i].Close - rows[i-1].Close)
	}
	return total > 0 && float64(side)*(rows[12].Close-rows[0].Close) >= total*0.25
}

// persistentBreak は直前10分を三区間取り、全区間の順行と量維持を検査します。
//
// 引数は足索引bars、突破足分mと方向side。返り値は逆張り見送りの有無（bool）。
func persistentBreak(bars map[int]controller.Candle, m, side int) bool {
	rows := window(bars, m-30, m)
	if len(rows) == 0 {
		return false
	}
	var vol [3]float64
	for k := 0; k < 3; k++ {
		block := rows[k*10 : k*10+10]
		if float64(side)*(block[9].Close-block[0].Open) <= 0 {
			return false
		}
		for _, c := range block {
			if !c.VolumeComplete {
				return false
			}
			vol[k] += c.Volume
		}
	}
	return vol[2] >= vol[1]
}

// SignalsAt は同秒に観測済みの全入口を返します。
//
// 引数は確定した価格秒at（time.Time）、米前取得が無い夜の許可postEligible（bool）。
// 返り値は[]Signal。438の見送りはVetoedでも伝え、追加通知との衝突に使います。
func (b *Base) SignalsAt(at time.Time, postEligible bool) []Signal {
	at = at.Truncate(time.Second)
	elapsed := at.Sub(b.start)
	if elapsed < 0 || elapsed >= 13*time.Hour-16*time.Minute {
		return nil
	}
	var result []Signal
	if elapsed%time.Minute == 0 {
		m := int(elapsed/time.Minute) - 1
		tp := b.bars[TOPIX]
		side, hi, lo := breakout(tp, m)
		post := !b.us.IsZero() && !at.Before(b.us)
		if side != 0 && (!post || postEligible) && supportsBreak(tp, m, side) && supportsBreak(b.bars[NK225], m, side) && !persistentBreak(tp, m, side) {
			name := topixPre
			if post {
				name = topixPost
			}
			result = append(result, Signal{At: at, Product: TOPIX, Side: -side, Source: name, Center: (hi + lo) / 2})
		}
		if s := b.revisit(at, m); s != 0 {
			result = append(result, Signal{At: at, Product: NK225, Side: s, Source: "価格板258"})
		}
		if !b.us.IsZero() && at.Equal(b.us.Add(5*time.Minute)) {
			if s := b.confirmOpen(); s != 0 {
				result = append(result, Signal{At: at, Product: NK225, Side: s, Source: "順行確認308", Priority: 1})
			}
		}
	}
	result = append(result, b.mps[at.Unix()]...)
	var extra []Signal
	for _, p := range []Instrument{TOPIX, NK225} {
		if !b.openQuote[p].Equal(at) {
			continue
		}
		core, vol := b.openSignals(at, p)
		if core.Side != 0 {
			result = append(result, core)
		}
		if vol.Side != 0 {
			extra = append(extra, vol)
		}
	}
	if len(result) == 0 {
		result = extra
	}
	for i, s := range result {
		if (s.Source == "反転MP320" || s.Source == "価格板258") && b.veto(at, s.Side) {
			result[i].Vetoed = true
		}
	}
	return result
}
