package strategy

import (
	"strings"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// rcTrailLot は指定の売買・尺度・往復費用で実約定から始まる日経mini一枚の口座を作ります。
//
// 引数: t(*testing.T)、side(int)、profile・costKey・cost(string) は報告先・方向・ルール名・費用式の名前と値です。
// 返り値: *Portfolio とfloat64 は建値5,000pt・片幅400ptの口座と当日の14時30分です。
func rcTrailLot(t *testing.T, side int, profile, costKey, cost string) (*Portfolio, float64) {
	t.Helper()
	start := float64(time.Date(2026, 11, 25, 8, 45, 0, 0, time.FixedZone("日本標準時", 9*3600)).Unix())
	old := rcAccount(t, "2026-11-25_Day", start, start+7*3600)
	cfg := old.Config
	cfg.Parameters.Method = strings.ToUpper(profile)
	set, err := rules.DefaultFor(profile)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuleExpressions = set.Expressions()
	cfg.RuleExpressions[costKey] = cost
	p, err := New(cfg, old.Session)
	if err != nil {
		t.Fatal(err)
	}
	rcObserve(t, p, start+1200, 4990, RC20Decision{MainSide: side, MainWidth: 400})
	rcFill(t, p, rcObserve(t, p, start+1201, 4990, RC20Decision{}), 5000)
	return p, start + 5*3600 + 45*60
}

// TestRC20CashTrailing は買売対称に清算側・費用境界・追随・返済遅延・再開待機を確認します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20CashTrailing(t *testing.T) {
	for _, side := range []int{1, -1} {
		p, window := rcTrailLot(t, side, "rc20_cash", "rc20.cash_cost_yen", "1077.0")
		at := window - 3600
		bid := func(move float64) float64 {
			if side == 1 {
				return 5000 + move
			}
			return 5000 - move - 10
		}
		// 310ptは費用後29,923円。320ptで起動し、350ptで床は26,423円に上がる。
		for i, move := range []float64{310, 200, 320, 350, 280} {
			if s := rcObserve(t, p, at+float64(i), bid(move), RC20Decision{}); s != nil || p.RC20.CloseReason != 0 {
				t.Fatal("到達前の返済", side, move)
			}
		}
		p = rcRestart(t, p)
		if s := rcObserve(t, p, at+5, bid(275), RC20Decision{}); s != nil || p.RC20.CashFloorYen != 26423 {
			t.Fatal("接触時の床又は遅延", side, p.RC20)
		}
		p = rcRestart(t, p)
		s := rcObserve(t, p, at+6, bid(260), RC20Decision{})
		if s == nil || s.Reason != rcCashTrail || s.ReasonCode != rcProtection || len(s.Targets) != 1 {
			t.Fatal("復元後の所有玉返済", side, s)
		}
		rcFill(t, p, s, 5000+260*float64(side))
		if p.RC20.Barrier == nil || p.RC20.CashTrigger != "" || p.RC20.WindowPeakYen != 0 {
			t.Fatal("再開条件又は建玉別の初期化", p.RC20)
		}
	}
}

// TestRC20CashWindow は窓外のピークを除き、終了前に触れた床だけを翌秒へ引き継ぐことを確認します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20CashWindow(t *testing.T) {
	for _, beforeEnd := range []bool{true, false} {
		p, window := rcTrailLot(t, 1, "rc20_cash", "rc20.cash_cost_yen", "76.0")
		rcObserve(t, p, window-1, 5250, RC20Decision{})
		rcObserve(t, p, window, 5070, RC20Decision{})
		if p.RC20.CloseReason != 0 || p.RC20.WindowPeakYen != 6924 {
			t.Fatal("窓前の最高益が窓内へ混入", p.RC20)
		}
		rcObserve(t, p, window+1, 5150, RC20Decision{})
		rcObserve(t, p, window+2, 5070, RC20Decision{})
		if p.RC20.CloseReason != 0 {
			t.Fatal("費用後1万5千円未満で起動")
		}
		rcObserve(t, p, window+3, 5160, RC20Decision{})
		p = rcRestart(t, p)
		touch := window + 1800
		if beforeEnd {
			touch--
		}
		rcObserve(t, p, touch, 5070, RC20Decision{})
		s := rcObserve(t, p, touch+1, 5060, RC20Decision{})
		if beforeEnd {
			if s == nil || s.Reason != rcCashWindow || p.RC20.CashFloorYen != 7962 {
				t.Fatal("窓内接触から窓終了後の返済", s, p.RC20)
			}
		} else if s != nil || p.RC20.CloseReason != 0 {
			t.Fatal("15時以降の新たな窓保護", s)
		}
	}
}

// TestRC20CashFixedPriority は同時接触の理由と1秒遅延中の固定注文の先着を照合します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20CashFixedPriority(t *testing.T) {
	p, window := rcTrailLot(t, 1, "rc20_cash", "rc20.cash_cost_yen", "76.0")
	rcObserve(t, p, window, 5310, RC20Decision{})
	rcObserve(t, p, window+1, 5080, RC20Decision{})
	if p.RC20.CashTrigger != rcCashTrail {
		t.Fatal("終日と窓の同時接触", p.RC20)
	}
	s := rcObserve(t, p, window+2, 5410, RC20Decision{})
	if s == nil || s.ReasonCode != rcTake || s.Reason != "RC20 固定利確" || p.RC20.Barrier != nil {
		t.Fatal("同時に返済可能な元の固定利確を優先", s)
	}
}
