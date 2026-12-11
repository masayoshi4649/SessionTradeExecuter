package night553

import (
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
)

// TestBaseOpenPriority は両銘柄の新枝よりも同秒の元枝を優先し、後から来た板で時刻を書き換えないことを確認します。
//
// 引数は試験t（*testing.T）。返り値なし。
func TestBaseOpenPriority(t *testing.T) {
	start := time.Date(2026, 11, 27, 17, 0, 0, 0, time.FixedZone("JST", 9*3600))
	open := start.Add(390 * time.Minute)
	b := NewBase(start, open)
	for _, p := range []Instrument{NK225, TOPIX} {
		b.AddMinute(p, controller.Candle{Time: start, Open: 10000, High: 10000, Low: 10000, Close: 10000, Closed: true})
		price := 10050.0
		if p == NK225 {
			price = 10100
		}
		for i := -30; i < 0; i++ {
			b.AddMinute(p, controller.Candle{Time: open.Add(time.Duration(i) * time.Minute), Open: price, Close: price, High: price, Low: price, Volume: 2, VolumeComplete: true, Closed: true})
		}
		q := Quote{At: open, Product: p, Bid: price, Ask: price + 1}
		b.ObserveBook(q, controller.Board{})
		q.At = q.At.Add(time.Second)
		b.ObserveBook(q, controller.Board{})
	}
	signals := b.SignalsAt(open, true)
	if len(signals) != 1 || signals[0].Source != largeOpen || signals[0].Side != 1 {
		t.Fatalf("寄付き同秒 %v", signals)
	}
	if got := b.SignalsAt(open.Add(time.Second), true); len(got) != 0 {
		t.Fatalf("同じ寄付きの再通知 %v", got)
	}
}

// TestBaseVetoRequiresCompleteWindow は438の二条件のそろい方と公表前・欠分を確認します。
//
// 引数は試験t（*testing.T）。返り値なし。
func TestBaseVetoRequiresCompleteWindow(t *testing.T) {
	start := time.Date(2026, 10, 8, 17, 0, 0, 0, time.FixedZone("JST", 9*3600))
	open := start.Add(330 * time.Minute)
	b := NewBase(start, open)
	for m := 0; m < 10; m++ {
		price := 100.0 + float64(m)
		b.AddMinute(NK225, controller.Candle{Time: open.Add(time.Duration(m) * time.Minute), Open: price, Close: price, Low: price, High: price, VolumeComplete: true, Volume: 1, Closed: true})
	}
	at := open.Add(10 * time.Minute)
	if b.veto(at.Add(-time.Second), -1) || !b.veto(at, -1) || b.veto(at, 1) {
		t.Fatal("確定秒と売買方向が438と異なります")
	}
	b.AddMinute(NK225, controller.Candle{Time: open, Open: 100, Close: 100, Low: 100, High: 100, Volume: 1, Closed: true})
	if b.veto(at, -1) {
		t.Fatal("不完全出来高があるのに438が見送りました")
	}
}
