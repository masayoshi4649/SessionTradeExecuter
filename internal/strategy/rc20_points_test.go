package strategy

import (
	"encoding/json"
	"math"
	"testing"
)

// TestRC20PointExecution は買い・売りの清算側で費用後の起動幅、反落幅と実際の返済原行を照合します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。復元後の証跡、注文数量、元価格までの再開待ちも照合します。
func TestRC20PointExecution(t *testing.T) {
	for _, side := range []int{1, -1} {
		p, window := rcTrailLot(t, side, "rc20_points", "rc20.cost_pt", "10.77")
		at := window - 3600
		bid := func(move float64) float64 {
			if side == 1 {
				return 5000 + move
			}
			return 5000 - move - 10
		}
		for i, move := range []float64{310, 215, 320, 350, 280} {
			if s := rcObserve(t, p, at+float64(i), bid(move), RC20Decision{}); s != nil || p.RC20.CloseReason != 0 {
				t.Fatalf("売買%d、順行幅%vで返済が早すぎます", side, move)
			}
		}
		p = rcRestart(t, p)
		if s := rcObserve(t, p, at+5, bid(275), RC20Decision{}); s != nil || p.RC20.PointsTrigger != rcPointTrail {
			t.Fatal("最高350ptから75ptの反落で接触を記録していません")
		}
		p = rcRestart(t, p)
		s := rcObserve(t, p, at+6, bid(270), RC20Decision{})
		if s == nil || s.Reason != rcPointTrail || s.ReasonCode != rcProtection || len(s.Targets) != 1 || s.Quantity != 1 {
			t.Fatalf("復元後の1秒後の所有玉返済が不一致 %v", s)
		}
		var evidence map[string]json.RawMessage
		if err := json.Unmarshal(s.Evidence, &evidence); err != nil || string(evidence["protection_floor_points"]) != "264.23" || evidence["cash_floor_yen"] != nil {
			t.Fatalf("費用後保護床の単位又は金額が不一致 %s", s.Evidence)
		}
		rcFill(t, p, s, 5000+270*float64(side))
		if p.RC20.Barrier == nil || p.RC20.PointsTrigger != "" || p.RC20.ProtectionFloorPoints != 0 {
			t.Fatal("決済後に保護状態を引き継いでいます", p.RC20)
		}
	}
}

// TestRC20PointScales は値幅判定だけを分離し、同一値動きに倍率や数量が混入しないことを確認します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。仮想の数値を与えるのは判定部だけで、複数枚や別商品の注文は生成しません。
func TestRC20PointScales(t *testing.T) {
	for _, multiplier := range []float64{10, 100, 1000} {
		for _, qty := range []int{1, 3, 10} {
			p, window := rcTrailLot(t, 1, "rc20_points", "rc20.cost_pt", "0.76")
			p.Config.PointValue = multiplier
			p.Core.Position.Quantity = qty
			p.markRC20Trail(window-2, 215, 300)
			if p.RC20.PointsTrigger != "" {
				t.Fatal("費用後300pt未満で終日追尾が起動", multiplier, qty)
			}
			p.markRC20Trail(window-1, 235, 310)
			if p.RC20.PointsTrigger != rcPointTrail || math.Abs(p.RC20.ProtectionFloorPoints-234.24) > 1e-9 {
				t.Fatal("倍率・枚数で終日の保護位置が変わりました", multiplier, qty)
			}
			// ----------------------------------------
			p.RC20 = &RC20Portfolio{}
			p.markRC20Trail(window-1, 240, 0)
			p.markRC20Trail(window, 150, 240)
			p.markRC20Trail(window+1, 70, 240)
			if p.RC20.PointsTrigger != "" {
				t.Fatal("窓外の最高値又は費用控除前の150ptで起動", multiplier, qty)
			}
			p.markRC20Trail(window+2, 160, 240)
			p.markRC20Trail(window+1799, 80, 240)
			if p.RC20.PointsTrigger != rcCashWindow || math.Abs(p.RC20.ProtectionFloorPoints-79.62) > 1e-9 || p.RC20.CloseAfter != window+1800 {
				t.Fatal("倍率・枚数で終盤の保護位置・注文時計が変わりました", multiplier, qty)
			}
			p.RC20 = &RC20Portfolio{WindowPeakPoints: 159.24}
			p.markRC20Trail(window+1800, 70, 240)
			if p.RC20.PointsTrigger != "" {
				t.Fatal("15時以降に窓内の床を新規発動", multiplier, qty)
			}
		}
	}
}

// TestRC20PointRestoreUnits は保存時の単位の取り違えを検出することを確かめます。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。値幅版が円額の窓内最高値を持つ不整合に対して復元が失敗します。
func TestRC20PointRestoreUnits(t *testing.T) {
	p, _ := rcTrailLot(t, 1, "rc20_points", "rc20.cost_pt", "0.76")
	p.RC20.WindowPeakYen = 20000
	data, err := p.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(data); err == nil {
		t.Fatal("円単位の保存値が値幅版に混入しています")
	}
}
