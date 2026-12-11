package strategy

import (
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
)

// TestNight553ProductFills は5商品の入口・出口が一枚で、参照指数の値幅と発注商品の円換算が復元後も保たれることを検証します。
//
// 引数は試験状態 t（*testing.T）。返り値はありません。
func TestNight553ProductFills(t *testing.T) {
	at := time.Date(2026, 12, 7, 17, 30, 0, 0, time.FixedZone("JST", 9*3600))
	session := Session{ID: "2026-12-07_Night", Kind: "Night", Start: float64(at.Add(-30 * time.Minute).Unix()),
		ForceClose: float64(at.Add(12 * time.Hour).Unix()), End: float64(at.Add(12*time.Hour + 30*time.Minute).Unix())}
	for _, tc := range []struct {
		product, reference                  string
		side                                int
		tick, multiplier, width, price, fee float64
	}{
		{"NK225", "NK225", 1, 10, 1000, 150, 60010, 275},
		{"NK225mini", "NK225", -1, 10, 100, 150, 60005, 38},
		{"NK225micro", "NK225", 1, 10, 10, 150, 60015, 11},
		{"TOPIX", "TOPIX", -1, .5, 10000, 15, 3001.5, 330},
		{"TOPIXmini", "TOPIX", 1, .5, 1000, 15, 3001.25, 41},
	} {
		t.Run(tc.product, func(t *testing.T) {
			params, err := ParametersForMethod(tc.reference, session.Kind, "NIGHT_553")
			if err != nil {
				t.Fatal(err)
			}
			cfg := Config{Reference: tc.reference, Product: tc.product, CoreQuantity: 2, ExtraMaxQuantity: 3, Cap: 5,
				LargeTick: tc.tick, PointValue: tc.multiplier, Parameters: params}
			p, err := New(cfg, session)
			if err != nil {
				t.Fatal(err)
			}
			wrong := night553.NK225
			if tc.reference == "NK225" {
				wrong = night553.TOPIX
			}
			candidate := night553.Signal{At: at, Product: wrong, Side: tc.side}
			if p.Open553(candidate) != nil {
				t.Fatal("別指数の通知で新規を予約しました")
			}
			candidate.Product = night553.Instrument(tc.reference)
			s := p.Open553(candidate)
			if s == nil || s.Quantity != 1 || s.Side != tc.side || s.Risk != tc.width {
				t.Fatalf("指数の値幅・方向・数量が不正です: %+v", s)
			}
			if p.Open553(candidate) != nil {
				t.Fatal("未確定の予約中に新規を発行しました")
			}
			if err = p.OnFill(Fill{ExecutionID: "新規", SignalID: s.ID, Time: float64(at.Unix() + 1), Price: tc.price, Quantity: 1, Fee: tc.fee}); err != nil {
				t.Fatal(err)
			}
			if err = p.OnOrderDone(s.ID); err != nil {
				t.Fatal(err)
			}

			// ----------------------------------------
			raw, err := p.Dump()
			if err != nil {
				t.Fatal(err)
			}
			p, err = Restore(raw)
			if err != nil {
				t.Fatal(err)
			}
			if p.Core.Position.Average != tc.price || p.Open553(candidate) != nil {
				t.Fatal("復元後の建値または保有中の新規禁止が不正です")
			}
			orders := p.Close553(at.Add(time.Minute), "固定利確")
			if len(orders) != 1 || orders[0].Quantity != 1 || orders[0].Side != -tc.side {
				t.Fatalf("返済依頼が不正です: %+v", orders)
			}
			exit := tc.price + float64(tc.side)*tc.width
			if err = p.OnFill(Fill{ExecutionID: "返済", SignalID: orders[0].ID, Time: float64(at.Unix() + 61), Price: exit, Quantity: 1, Fee: tc.fee}); err != nil {
				t.Fatal(err)
			}
			if err = p.OnOrderDone(orders[0].ID); err != nil {
				t.Fatal(err)
			}
			pos := p.Core.Position
			if pos.Quantity != 0 || pos.Realized != tc.width*tc.multiplier || pos.Fees != tc.fee*2 {
				t.Fatalf("商品の実約定損益が不正です: %+v", pos)
			}
		})
	}
}
