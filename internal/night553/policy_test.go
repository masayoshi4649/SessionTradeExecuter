package night553

import (
	"encoding/json"
	"testing"
	"time"
)

// TestPolicyWallAndReservation は取得・保護・元壁・共有予約を時系列で照合します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。
func TestPolicyWallAndReservation(t *testing.T) {
	start := time.Date(2026, 10, 1, 17, 0, 0, 0, time.FixedZone("JST", 9*3600))
	a := start.Add(time.Hour)
	p := NewPolicy(start, start.Add(5*time.Hour+30*time.Minute))
	sig := Signal{At: a, Product: TOPIX, Side: 1, Source: topixPre, Center: 4004}
	nk := Signal{At: a, Product: NK225, Side: 1, Source: "価格板258"}
	s, ok := p.Select(a, []Signal{nk, sig}, nil)
	if !ok || s.Product != TOPIX {
		t.Fatal("両建て競合でTOPIX優先を守らない")
	}
	if _, ok = p.Select(a.Add(time.Second), []Signal{nk}, nil); ok {
		t.Fatal("TOPIX予約中に新規")
	}
	p.OnEntryFill(a.Add(time.Second), 4000)
	if p.PostEligible() {
		t.Fatal("寄前取得後の米後379を許可")
	}
	q := Quote{At: a.Add(2 * time.Second), Product: TOPIX, Bid: 4004, Ask: 4004.5}
	if r := p.OnQuote(q); r != "" {
		t.Fatal(r)
	}
	q.At, q.Bid, q.Ask = a.Add(3*time.Second), 4002, 4002.5
	if r := p.OnQuote(q); r != "保護" {
		t.Fatalf("中心起動・高値半値で保護 %q", r)
	}
	at := a.Add(4 * time.Second)
	p.OnExitFill(at, 4002)
	sig.At = at
	if _, ok = p.Select(at, []Signal{sig}, nil); ok {
		t.Fatal("返済秒の再入場")
	}
	// ----------------------------------------
	extra := Signal{At: at.Add(time.Second), Product: TOPIX, Side: -1, Source: absorption, Priority: 10, Post524: true}
	if _, ok = p.Select(extra.At, nil, []Signal{extra}); ok {
		t.Fatal("通常524は元壁を越えられない")
	}
	extra.First522 = true
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var resumed Policy
	if err = json.Unmarshal(data, &resumed); err != nil {
		t.Fatal(err)
	}
	for _, state := range []*Policy{p, &resumed} {
		later := *state
		laterWall := *state.Wall
		later.Wall = &laterWall
		later.OnQuote(Quote{At: extra.At.Add(time.Second), Product: TOPIX, Bid: 4003, Ask: 4003.5})
		if _, ok = later.Select(extra.At, nil, []Signal{extra}); ok {
			t.Fatal("他の商品端末で通知より後に観測した元壁で522を許可")
		}
		if _, ok = state.Select(extra.At, nil, []Signal{extra}); !ok {
			t.Fatal("連続した元壁中の522を拒否")
		}
		state.OnEntryCancel(extra.At.Add(30 * time.Second))
		q.At, q.Bid, q.Ask = extra.At.Add(31*time.Second), 4015, 4015.5
		state.OnQuote(q)
		sig.At = q.At
		if _, ok = state.Select(sig.At, []Signal{sig}, nil); ok {
			t.Fatal("元壁到達と同じ秒で再取得")
		}
		sig.At = sig.At.Add(time.Second)
		if _, ok = state.Select(sig.At, []Signal{sig}, nil); !ok {
			t.Fatal("元壁到達の翌秒に枠が開かない")
		}
	}
}

// TestPolicyUSExitAndGap は米寄りの二枝、追加の単純IFD、空白後の当夜拘束を確認します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。
func TestPolicyUSExitAndGap(t *testing.T) {
	start := time.Unix(1790841600, 0)
	us := start.Add(5*time.Hour + 30*time.Minute)
	tests := []struct {
		branch        string
		side          int
		first, second float64
		expected      string
	}{
		{largeOpen, 1, 50300, 50020, ""},
		{mediumOpen, -1, 49870, 49950, "半値保護"},
		{absorption, 1, 50130, 50020, ""},
		{absorption, -1, 50149, 50150, "固定損切"},
	}
	for _, tc := range tests {
		p := NewPolicy(start, us)
		s := Signal{At: us, Product: NK225, Source: tc.branch, Side: tc.side}
		if _, ok := p.Select(us, []Signal{s}, nil); !ok {
			t.Fatal("予約失敗")
		}
		p.OnEntryFill(us.Add(time.Second), 50000)
		for i, price := range []float64{tc.first, tc.second} {
			q := Quote{At: us.Add(time.Duration(i+2) * time.Second), Product: NK225, Bid: price, Ask: price + 10}
			if tc.side < 0 {
				q.Bid, q.Ask = price-10, price
			}
			r := p.OnQuote(q)
			if i == 1 && r != tc.expected {
				t.Fatalf("%s 売買%d 返済%q 期待%q", tc.branch, tc.side, r, tc.expected)
			}
		}
	}
	// ----------------------------------------
	p := NewPolicy(start, us)
	s := Signal{At: us, Product: TOPIX, Source: absorption, Side: 1, Post524: true}
	if _, ok := p.Select(us, nil, []Signal{s}); !ok {
		t.Fatal("米後の通常取得に失敗")
	}
	p.OnEntryFill(us.Add(time.Second), 4000)
	if r := p.OnClock(us.Add(121 * time.Second)); r != "" {
		t.Fatal("120秒丁度の気配間隔で誤返済")
	}
	at := us.Add(122 * time.Second)
	if r := p.OnClock(at); r != "保有中の気配空白" || !p.Halted {
		t.Fatal("空白後の保有を見失った")
	}
	p.OnExitFill(at.Add(time.Second), 3998)
	s.At = at.Add(2 * time.Second)
	if _, ok := p.Select(s.At, nil, []Signal{s}); ok {
		t.Fatal("空白のある夜に新規を再開")
	}
}
