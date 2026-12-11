package night553

import (
	"math"
	"sort"
	"time"
)

// wallState はTOPIXの保護返済後、元の建値と売買方向で±15ptに達したかを監視します。
type wallState struct {
	Entry              float64
	Side               int
	Last, Hit          time.Time
	Broken, Profitable bool
}

// Policy は両指数で一つだけの予約・保有と、保護後のTOPIX元壁を保持します。
// 公開フィールドは未確定の予約・返済要求も含む保存復元用です。
type Policy struct {
	Start, USOpen                    time.Time
	Pending, Holding                 *Signal
	EntryPrice, Peak                 float64
	FilledAt, LastQuote, BusyThrough time.Time
	TriggeredAt                      time.Time
	ExitReason                       string
	Halted, AcquiredBeforeUS         bool
	Wall                             *wallState
	LastTOPIX                        Quote
}

// NewPolicy は指定の夜に対する一枚枠を初期化します。
//
// 引数 start, usOpen (time.Time) は大阪17時と米国現物寄付き。休場は寄付きに零値を渡します。
// 返り値 (*Policy) は当夜の口座です。
func NewPolicy(start, usOpen time.Time) *Policy {
	return &Policy{Start: start, USOpen: usOpen}
}

// PostEligible は米前の実取得を条件に米後379を許すかを返します。
//
// 引数はありません。返り値 (bool) は米国開場日に米前の実取得がなかったことを示します。
func (p *Policy) PostEligible() bool {
	return !p.USOpen.IsZero() && !p.AcquiredBeforeUS
}

// NeedsQuote は執行またはTOPIXの元壁判定に気配が必要な商品を返します。
//
// 引数 product (Instrument) は対象指数、返り値 (bool) は監視の要否です。
func (p *Policy) NeedsQuote(product Instrument) bool {
	wallActive := product == TOPIX && p.Wall != nil && !p.Wall.Broken && p.Wall.Hit.IsZero()
	return (p.Pending != nil && p.Pending.Product == product) || (p.Holding != nil && p.Holding.Product == product) || wallActive
}

// Select は同秒の既存通知を優先し、壁・一枚枠を検査して一件を予約します。
//
// 引数 at (time.Time), base, addon ([]Signal) は審査秒・同秒の既存通知・同秒の追加通知です。
// 返り値 (Signal, bool) は新たに予約した通知とその有無です。
func (p *Policy) Select(at time.Time, base, addon []Signal) (Signal, bool) {
	at = at.Truncate(time.Second)
	if p.Halted || p.Pending != nil || p.Holding != nil || !at.After(p.BusyThrough) ||
		at.Before(p.Start.Add(20*time.Minute)) || !at.Before(p.Start.Add(12*time.Hour+44*time.Minute)) {
		return Signal{}, false
	}
	// 同秒には棄却前の元通知も追加の初回を消費する。予約中の夜でも構成側は初回を消費済み。
	candidates := make([]Signal, 0, len(base)+len(addon))
	hasOriginal := false
	for _, sig := range base {
		if sig.At.Truncate(time.Second).Equal(at) {
			hasOriginal = true
			if !sig.Vetoed {
				candidates = append(candidates, sig)
			}
		}
	}
	if !hasOriginal {
		var post *Signal
		for _, sig := range addon {
			if sig.At.Truncate(time.Second).Equal(at) {
				candidates = append(candidates, sig)
				if sig.Post524 {
					copy := sig
					post = &copy
				}
			}
		}
		// 別通知が同秒なら524だけを審査する。同一商品・方向なら522の例外権だけを併合する。
		if post != nil {
			for _, sig := range candidates {
				if sig.First522 && sig.Product == post.Product && sig.Side == post.Side {
					post.First522 = true
				}
			}
			candidates = []Signal{*post}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		x, y := candidates[i], candidates[j]
		if x.Product != y.Product {
			return x.Product == TOPIX
		}
		if x.Priority != y.Priority {
			return x.Priority < y.Priority
		}
		return x.Rank < y.Rank
	})
	seenNK := false
	for _, sig := range candidates {
		if sig.Side != 1 && sig.Side != -1 || sig.Product != NK225 && sig.Product != TOPIX {
			continue
		}
		if sig.Product == NK225 && seenNK {
			continue
		}
		if sig.Product == NK225 {
			seenNK = true
		}
		w := p.Wall
		blocked := sig.Product == TOPIX && w != nil && (w.Hit.IsZero() || !at.After(w.Hit))
		if blocked {
			if !sig.First522 || !w.Profitable || w.Broken || at.Before(w.Last) || at.Sub(w.Last) > 120*time.Second {
				continue
			}
		} else if sig.First522 && !sig.Post524 {
			continue
		}
		if sig.Source == topixPost && (!p.PostEligible() || at.Before(p.USOpen)) {
			continue
		}
		p.Pending = &sig
		return sig, true
	}
	return Signal{}, false
}

// OnEntryFill は実際の新規約定で保有に移し、米国寄付きまでの取得を記録します。
//
// 引数 at (time.Time), price (float64) は約定時刻・建値です。返り値はありません。
func (p *Policy) OnEntryFill(at time.Time, price float64) {
	if p.Pending == nil || price <= 0 {
		return
	}
	at = at.Truncate(time.Second)
	p.Holding, p.Pending = p.Pending, nil
	p.EntryPrice, p.Peak = price, 0
	p.FilledAt, p.LastQuote = at, at
	p.ExitReason, p.TriggeredAt = "", time.Time{}
	if !p.USOpen.IsZero() && p.Holding.At.Before(p.USOpen) && !at.After(p.USOpen) {
		p.AcquiredBeforeUS = true
	}
}

// OnEntryCancel は新規が成立せず終了した際、同じ予約窓内の再発注を止めます。
//
// 引数 at (time.Time) は取消・失効の確認時刻です。返り値はありません。
func (p *Policy) OnEntryCancel(at time.Time) {
	if p.Pending == nil {
		return
	}
	p.BusyThrough = p.Pending.At.Add(30 * time.Second).Truncate(time.Second)
	if now := at.Truncate(time.Second); now.After(p.BusyThrough) {
		p.BusyThrough = now
	}
	p.Pending = nil
}

// observeWall は保護返済以降の清算側で、空白前に最初に到達した元壁の秒を記録します。
//
// 引数 q (Quote) は正常なTOPIXの気配です。返り値はありません。
func (p *Policy) observeWall(q Quote) {
	w := p.Wall
	if w == nil || w.Broken || !w.Hit.IsZero() || q.At.Before(w.Last) ||
		!q.At.Before(p.Start.Add(12*time.Hour+44*time.Minute)) {
		return
	}
	if q.At.Sub(w.Last) > 120*time.Second {
		w.Broken = true
		return
	}
	w.Last = q.At
	price := q.Bid
	if w.Side < 0 {
		price = q.Ask
	}
	if math.Abs(price-w.Entry) >= 15 {
		w.Hit = q.At
	}
}

// OnExitFill は実返済後に共有枠を解放し、保護で返済したTOPIXだけ元壁監視を始めます。
//
// 引数 at (time.Time), price (float64) は約定時刻と返済価格です。返り値はありません。
func (p *Policy) OnExitFill(at time.Time, price float64) {
	if p.Holding == nil || price <= 0 {
		return
	}
	at = at.Truncate(time.Second)
	if p.Holding.Product == TOPIX && p.ExitReason == "保護" {
		net := (price-p.EntryPrice)*float64(p.Holding.Side) - 0.5836
		p.Wall = &wallState{Entry: p.EntryPrice, Side: p.Holding.Side, Last: at, Profitable: net > 0}
		if p.LastTOPIX.At.Equal(at) {
			p.observeWall(p.LastTOPIX)
		}
	}
	p.BusyThrough = at
	p.Holding = nil
	p.LastQuote, p.FilledAt, p.TriggeredAt = time.Time{}, time.Time{}, time.Time{}
	p.EntryPrice, p.Peak, p.ExitReason = 0, 0, ""
}

// trigger は先に発動した返済理由とその秒を固定します。
//
// 引数 at (time.Time), reason (string) は発動時計と理由。返り値 (string) は保有中の返済要求です。
func (p *Policy) trigger(at time.Time, reason string) string {
	if p.ExitReason == "" {
		p.ExitReason, p.TriggeredAt = reason, at
	}
	return p.ExitReason
}

// OnClock は米寄り30分・場末・気配不明を板受信の有無によらず確認します。
//
// 引数 at (time.Time) は現在の時計、返り値 (string) は返済理由、空なら要求なしです。
func (p *Policy) OnClock(at time.Time) string {
	if p.Holding == nil {
		return ""
	}
	at = at.Truncate(time.Second)
	if p.ExitReason != "" {
		if at.Sub(p.TriggeredAt) > 30*time.Second {
			p.Halted = true
		}
		return p.ExitReason
	}
	if at.Sub(p.LastQuote) > 120*time.Second {
		p.Halted = true
		return p.trigger(at, "保有中の気配空白")
	}
	if !p.USOpen.IsZero() && (p.Holding.Source == largeOpen || p.Holding.Source == mediumOpen) {
		deadline := p.USOpen.Add(30 * time.Minute)
		if !at.Before(deadline) {
			return p.trigger(deadline, "寄後30分返済")
		}
	}
	deadline := p.Start.Add(12*time.Hour + 44*time.Minute)
	if !at.Before(deadline) {
		return p.trigger(deadline, "場末")
	}
	return ""
}

// OnQuote は清算側のラージ気配で固定壁と枝専用の費用後半値保護を判定します。
//
// 引数 q (Quote) は物理行順の板です。返り値 (string) は当該商品の返済理由、空なら要求なしです。
func (p *Policy) OnQuote(q Quote) string {
	if !(q.Bid > 0 && q.Ask > q.Bid) {
		return ""
	}
	q.At = q.At.Truncate(time.Second)
	if q.Product == TOPIX && !q.At.Before(p.LastTOPIX.At) {
		p.LastTOPIX = q
		p.observeWall(q)
	}
	pos := p.Holding
	if pos == nil || pos.Product != q.Product || q.At.Before(p.LastQuote) {
		return ""
	}
	if reason := p.OnClock(q.At); reason != "" {
		return reason
	}
	p.LastQuote = q.At
	closePrice := q.Bid
	if pos.Side < 0 {
		closePrice = q.Ask
	}
	move := (closePrice - p.EntryPrice) * float64(pos.Side)
	width, cost := 150.0, 10.77
	if pos.Product == TOPIX {
		width, cost = 15, 0.5836
	}
	net := move - cost
	p.Peak = math.Max(p.Peak, net)

	// ----------------------------------------
	if pos.Source == largeOpen {
		return ""
	}
	if pos.Source == mediumOpen {
		if p.Peak >= 112.5 && net <= p.Peak/2 {
			return p.trigger(q.At, "半値保護")
		}
		return ""
	}
	if move >= width {
		return p.trigger(q.At, "固定利確")
	}
	if move <= -width {
		return p.trigger(q.At, "固定損切")
	}
	if pos.Product == TOPIX && (pos.Source == topixPre || pos.Source == topixPost) {
		activation := 11.25
		center := (pos.Center-p.EntryPrice)*float64(pos.Side) - cost
		if pos.Center > 0 && center > 0 && center < activation {
			activation = center
		}
		if p.Peak >= activation && net <= p.Peak/2 {
			return p.trigger(q.At, "保護")
		}
	}
	return ""
}
