package strategy

import (
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// TestRC20ReentryPriceStructure は売買対称性、等号、未確定足と欠測の扱いを照合します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20ReentryPriceStructure(t *testing.T) {
	p, _ := rcTrailLot(t, 1, rules.RC20ReentryProfile, "rc20.reentry_mp_guard", "true")
	for _, side := range []int{1, -1} {
		for _, c := range []struct {
			open, close float64
			skip        bool
		}{{2, -2, true}, {-2, -1, false}, {3, 2, false}, {-1, -1, false}, {1, 0, false}} {
			r := rc20Reentry{StopSide: side}
			q := rcReservation{At: 603, Side: side, Reason: rcMain, Width: 150}
			r.observe(420, 4900)
			r.observe(480, 5100)
			r.observe(540, 5000+float64(side)*c.open)
			r.observe(549, 5000+float64(side)*c.close)
			// 新しい分に有効な約定がなくても、直前の完成3分は利用できる。
			r.observe(602, 0)
			if got := r.skip(&q, p.Rules); got != c.skip {
				t.Fatal("現在分の約定値なし", side, c, got)
			}
			r.observe(603, 9000)
			if got := r.skip(&q, p.Rules); got != c.skip {
				t.Fatal("未確定分の急騰を含めた", side, c, got)
			}
		}
	}
	// ----------------------------------------
	r := rc20Reentry{StopSide: 1}
	r.observe(420, 4700)
	r.observe(540, 4900)
	for _, c := range []struct {
		side, reason int
		width        float64
		skip         bool
	}{{1, rcMain, 150, true}, {-1, rcMain, 150, false}, {1, rcMain, 350, false}, {1, rcFallback, 150, false}} {
		q := rcReservation{At: 603, Side: c.side, Reason: c.reason, Width: c.width}
		if got := r.skip(&q, p.Rules); got != c.skip {
			t.Fatal("分の欠測時の対象", c, got)
		}
	}
}

// TestRC20ReentryActualFills は通知・注文終了と約定を区別し、二度の実損切り後に再起動して休止境界を照合します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20ReentryActualFills(t *testing.T) {
	p, at := rcTrailLot(t, 1, rules.RC20ReentryProfile, "rc20.reentry_pause_sec", "1800.0")
	empty := RC20Decision{}
	stop := rcObserve(t, p, at, 4590, empty)
	if stop == nil || stop.ReasonCode != rcStop || p.RC20.Reentry.LatestStop != 0 {
		t.Fatal("最初の固定損切りの発注前後", stop, p.RC20.Reentry)
	}
	stop.Time += 2
	rcFill(t, p, stop, 4585)
	p = rcRestart(t, p)
	if r := p.RC20.Reentry; r.StopSide != 1 || r.LatestStop != at+2 || r.PreviousStop != 0 {
		t.Fatal("実返済の時刻と方向", r)
	}
	buy := RC20Decision{MainSide: 1, MainWidth: 150}
	rcObserve(t, p, at+3, 4600, buy)
	if p.RC20.Reservation != nil || p.RC20.Reentry.StopSide != 1 {
		t.Fatal("同方向MPの欠測による見送り", p.RC20)
	}
	sell := RC20Decision{MainSide: -1, MainWidth: 150}
	rcObserve(t, p, at+4, 4600, sell)
	order := rcObserve(t, p, at+5, 4600, empty)
	if order == nil || p.RC20.Reentry.StopSide != 1 {
		t.Fatal("反対方向の予約又は未約定での消去", order, p.RC20.Reentry)
	}
	rcFill(t, p, order, 4600)
	p = rcRestart(t, p)
	if r := p.RC20.Reentry; r.StopSide != 0 || r.LatestStop != at+2 {
		t.Fatal("新規約定で技術条件だけを消去", r)
	}
	// ----------------------------------------
	stop = rcObserve(t, p, at+100, 4740, empty)
	if stop == nil || stop.ReasonCode != rcStop {
		t.Fatal("2回目の固定損切り", stop)
	}
	stop.Time += 3
	rcFill(t, p, stop, 4760)
	p = rcRestart(t, p)
	rcObserve(t, p, at+104, 4760, buy)
	rcObserve(t, p, at+1902.9, 4760, RC20Decision{MainSide: -1, MainWidth: 350})
	if p.RC20.Reservation != nil || p.RC20.Reentry.LatestStop != at+103 {
		t.Fatal("休止中に新しい予約が成立", p.RC20)
	}
	rcObserve(t, p, at+1903, 4760, buy)
	order = rcObserve(t, p, at+1904, 4760, empty)
	if order == nil || order.Side != 1 {
		t.Fatal("休止終了時刻の入口", order)
	}
	rcFill(t, p, order, 4760)
	take := rcObserve(t, p, at+1905, 4910, empty)
	if take == nil || take.ReasonCode != rcTake {
		t.Fatal("旧値幅での固定利確", take)
	}
	rcFill(t, p, take, 4910)
	if r := p.RC20.Reentry; r.PreviousStop != 0 || r.LatestStop != 0 || r.StopSide != 0 {
		t.Fatal("固定利確を挟んだ連続損切り", r)
	}
}

// TestRC20ReentryWindowAndSwitches は二返済の間隔と再予約の時計、独立した設定、保存状態の破損を検査します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20ReentryWindowAndSwitches(t *testing.T) {
	p, _ := rcTrailLot(t, 1, rules.RC20ReentryProfile, "rc20.reentry_pause_sec", "1800.0")
	r := rc20Reentry{}
	q := rcReservation{Side: 1, Reason: rcMain, Width: 350}
	for _, c := range []struct {
		second, at float64
		skip       bool
	}{{1900, 3699.9, true}, {1900, 3700, false}, {1900.1, 1901.1, false}} {
		r.recordClose(rcTake, 1, 50)
		r.recordClose(rcStop, 1, 100)
		r.recordClose(rcStop, -1, c.second)
		q.At = c.at
		if got := r.skip(&q, p.Rules); got != c.skip {
			t.Fatal("連続損切り判定と休止の等号", c, got)
		}
	}
	// ----------------------------------------
	r.recordClose(rcStop, 1, 2000)
	q.At, q.Width = 2001, 150
	p, _ = rcTrailLot(t, 1, rules.RC20ReentryProfile, "rc20.reentry_pause_sec", "0.0")
	if !r.skip(&q, p.Rules) {
		t.Fatal("休止を無効にしても技術条件は有効")
	}
	q.Width = 350
	if r.skip(&q, p.Rules) {
		t.Fatal("休止無効でも他枝を棄却")
	}
	p, _ = rcTrailLot(t, 1, rules.RC20ReentryProfile, "rc20.reentry_mp_guard", "false")
	q.Width = 150
	if !r.skip(&q, p.Rules) {
		t.Fatal("技術条件を無効にしても連続損切り休止は有効")
	}
	q.At = 3800
	if r.skip(&q, p.Rules) {
		t.Fatal("技術条件無効・休止終了後のMPを棄却")
	}
	r.observe(601, 4500)
	r.Bars[3].Close = 5000
	if r.valid(2000, 0) {
		t.Fatal("高値を超える終値を復元")
	}
}
