package strategy

import (
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// rcOppositeLot は反対通知の条件を指定し、実取得済み1枚から試験を始めます。
//
// 引数: t(*testing.T)、side(int)、exit, reverse(string) は報告先、保有方向、返済式、反転を許す式です。
// 返り値: *Portfolio は建値5,000・片幅400の実建玉、float64 は観測を開始する時刻です。
func rcOppositeLot(t *testing.T, side int, exit, reverse string) (*Portfolio, float64) {
	t.Helper()
	p, at := rcTrailLot(t, side, rules.RC20OppositeProfile, "rc20.opposite_exit", exit)
	p.Config.RuleExpressions["rc20.opposite_reverse"] = reverse
	p.Config.RuleExpressions["rc20.opposite_wait"] = "false"
	if err := p.bindRules(); err != nil {
		t.Fatal(err)
	}
	return p, at - 1800
}

// TestRC20OppositeLossPair は清算側の逆行と新着の反対主通知2件による返済だけを売買対称に照合します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。観測時に即時約定せず、復元を経た次の気配で元の建玉だけが決済されることを確認します。
func TestRC20OppositeLossPair(t *testing.T) {
	for _, side := range []int{1, -1} {
		p, at := rcOppositeLot(t, side, "move < 0.0 && opposite_pair", "false")
		loss := 5000 - 40*float64(side)
		profit := 5000 + 40*float64(side)
		if side < 0 {
			loss -= 10
			profit -= 10
		}
		opposite := RC20Decision{MainSide: -side, MainWidth: 150}
		rcObserve(t, p, at, loss, RC20Decision{FallbackSide: -side, FallbackWidth: 200})
		rcObserve(t, p, at+1, loss, opposite)
		rcObserve(t, p, at+2, profit, opposite)
		rcObserve(t, p, at+3, loss, RC20Decision{})
		rcObserve(t, p, at+4, loss, RC20Decision{MainSide: side, MainWidth: 400})
		rcObserve(t, p, at+5, loss, opposite)
		rcObserve(t, p, at+186, loss, opposite)
		if p.RC20.Opposite != nil {
			t.Fatal("補完、間の同方向通知、古い通知、判定後の逆行を返済条件に誤用しました", side)
		}
		hold := p.RC20.HoldID
		if s := rcObserve(t, p, at+187, loss, opposite); s != nil || p.RC20.Opposite == nil {
			t.Fatal("反対通知から取得した判断と発注の時計が不正です", side, s)
		}
		p = rcRestart(t, p)
		if s := rcObserve(t, p, at+187.9, loss, RC20Decision{}); s != nil {
			t.Fatal("1秒を待たずに返済を発注しました", s)
		}
		s := rcObserve(t, p, at+188, loss, RC20Decision{})
		if s == nil || s.ReasonCode != rcOpposite || s.Quantity != 1 || s.Targets[0] != (LotTarget{hold, 1}) {
			t.Fatal("反対通知による所有玉の返済が不正です", side, s)
		}
		rcFill(t, p, s, loss)
		if p.RC20.Reservation != nil || p.RC20.Barrier != nil {
			t.Fatal("返済専用で反転予約又は元IFDの待機が残りました")
		}
		rcObserve(t, p, at+189, loss, opposite)
		if q := p.RC20.Reservation; q == nil || q.Reason != rcMain {
			t.Fatal("手仕舞い後の新しい主入口を取得できません", q)
		}
	}
}

// TestRC20OppositeReverse は元玉の決済約定と反転取得の間の一枚制限、保存復元、期限を検査します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。既存出口の先着や品質取消の場合に反転玉を取得しないことも確認します。
func TestRC20OppositeReverse(t *testing.T) {
	for _, scenario := range []string{"反転", "有効期限", "返済約定遅延", "返済板遅延", "品質取消", "固定損切先着", "旧保護先着", "手動停止"} {
		t.Run(scenario, func(t *testing.T) {
			p, at := rcOppositeLot(t, 1, "true", "true")
			if scenario == "旧保護先着" {
				rcObserve(t, p, at-2, 5340, RC20Decision{})
			}
			d := RC20Decision{MainSide: -1, MainWidth: 150}
			if scenario == "有効期限" {
				d.ValidUntil = at + 2
			}
			rcObserve(t, p, at, 5340, d)
			if s := rcObserve(t, p, at+0.5, 5340, RC20Decision{MainSide: 1, MainWidth: 400, CancelPending: scenario == "品質取消"}); s != nil {
				t.Fatal("未返済での同時反転", s)
			}
			bid, expected := 5340.0, rcOpposite
			if scenario == "固定損切先着" {
				bid, expected = 4590, rcStop
			}
			if scenario == "旧保護先着" {
				bid, expected = 5250, rcProtection
			}
			closeAt := at + 1
			if scenario == "返済板遅延" {
				closeAt = at + 40
			}
			s := rcObserve(t, p, closeAt, bid, RC20Decision{})
			if scenario == "旧保護先着" {
				if s != nil {
					t.Fatal("既存追尾の先着を待たずに反対通知返済", s)
				}
				s = rcObserve(t, p, at+2, bid, RC20Decision{})
			}
			if s == nil || s.Action != "close" || s.ReasonCode != expected {
				t.Fatal("先着の返済理由が不正です", s)
			}
			if scenario == "手動停止" {
				p.Flatten(s.Time, "手動停止")
			}
			fillTime := s.Time
			if scenario == "返済約定遅延" {
				fillTime = at + 30
			}
			if err := p.OnFill(Fill{ExecutionID: s.ID + "返済", SignalID: s.ID, Time: fillTime, Price: bid,
				Quantity: 1, Closed: s.Targets}); err != nil {
				t.Fatal(err)
			}
			p = rcRestart(t, p)
			if err := p.OnOrderDone(s.ID); err != nil {
				t.Fatal(err)
			}
			if o := rcObserve(t, p, fillTime, bid, RC20Decision{}); o != nil {
				t.Fatal("返済と同時刻に新規を発行しました", o)
			}
			o := rcObserve(t, p, fillTime+1, bid, RC20Decision{})
			if scenario == "反転" {
				if o == nil || o.Action != "new" || o.Side != -1 || o.Quantity != 1 || o.Risk != 150 || o.ReasonCode != rcReverse || o.ValidUntil != at+30 {
					t.Fatal("反対主通知の側・幅又は当初期限の引継ぎが不正です", o)
				}
				rcFill(t, p, o, bid)
				if p.Core.Position.Side != -1 || p.Core.Position.Quantity != 1 || p.RC20.Opposite != nil {
					t.Fatal("反転新規の所有が不正です")
				}
			} else if o != nil || p.RC20.Reservation != nil {
				t.Fatal("期限・品質・先着出口・停止の後に反転新規を作りました", o, p.RC20.Reservation)
			}
		})
	}
}

// TestRC20OppositeWait は反対側の通知幅による判別と、実返済後の元幅での再開を確認します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。未約定終了を挟み、バーの待機は実際に手放した時だけ開始することを検査します。
func TestRC20OppositeWait(t *testing.T) {
	p, at := rcOppositeLot(t, 1, "signal_width == 150.0", "false")
	p.Config.RuleExpressions["rc20.opposite_wait"] = "true"
	if err := p.bindRules(); err != nil {
		t.Fatal(err)
	}
	opposite := RC20Decision{MainSide: -1, MainWidth: 150}
	rcObserve(t, p, at, 4970, RC20Decision{MainSide: -1, MainWidth: 350})
	if p.RC20.Opposite != nil {
		t.Fatal("指定外の反対主通知で返済")
	}
	rcObserve(t, p, at+1, 4970, opposite)
	s := rcObserve(t, p, at+2, 4970, RC20Decision{})
	if s == nil || p.RC20.Barrier != nil {
		t.Fatal("返済要求だけで再開待機を開始しました", s)
	}
	if err := p.OnOrderDone(s.ID); err != nil {
		t.Fatal(err)
	}
	p = rcRestart(t, p)
	s = rcObserve(t, p, at+3, 4970, RC20Decision{})
	if s == nil || s.ReasonCode != rcOpposite || p.RC20.Barrier != nil {
		t.Fatal("未約定終了後の所有・返済意図が不正です", s)
	}
	rcFill(t, p, s, 4970)
	p = rcRestart(t, p)
	if b := p.RC20.Barrier; b == nil || b.Entry != 5000 || b.Width != 400 || b.Side != 1 {
		t.Fatal("元の建値・幅・清算側を再開待機に引き継ぎません", b)
	}
	rcObserve(t, p, at+4, 5150, opposite)
	rcObserve(t, p, at+5, 5400, opposite)
	if p.RC20.Barrier != nil || p.RC20.Reservation != nil {
		t.Fatal("元価格の到達行は再開待機の解除のみ", p.RC20)
	}
	rcObserve(t, p, at+6, 5390, opposite)
	if q := p.RC20.Reservation; q == nil || q.Reason != rcMain {
		t.Fatal("元価格に達した後の新規主入口を予約できません", q)
	}
	p.Config.RuleExpressions["rc20.opposite_reverse"] = "true"
	if err := p.bindRules(); err == nil {
		t.Fatal("ドテンと再開待機を同時指定できました")
	}
}
