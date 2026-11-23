package rcsignal

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"testing"
)

type goldenScene struct {
	ID, Contract string
	Start, End   float64
	One, Five    []Bar
	Ticks        [][8]float64
}

// TestHistorical は全ての適格q0と主・補完を独立した研究の原行順と照合します。
//
// 引数: t(*testing.T)。同梱の確定足と原行の先頭を日順に再生します。
// 返り値: なし。最初の不一致を時刻・売買側・条件幅付きで報告します。
func TestHistorical(t *testing.T) {
	path := os.Getenv("RC20_SIGNAL_FIXTURE")
	if path == "" {
		path = "testdata/研究入口.json.gz"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stream, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var scenes []goldenScene
	if err = json.NewDecoder(stream).Decode(&scenes); err != nil {
		t.Fatal(err)
	}
	decisions, main, fallback, days, mismatches := 0, 0, 0, 0, 0
	for i, s := range scenes {
		if len(s.Ticks) == 0 {
			continue
		}
		days++
		e := New(s.ID, s.Contract, s.Start, s.End)
		for _, prior := range scenes[:i] {
			if err = e.Prime(prior.ID, prior.Contract, prior.Start, prior.End, prior.Five); err != nil {
				t.Fatal(err)
			}
		}
		e.Candles(5, s.Five)
		e.Candles(1, s.One)
		for _, r := range s.Ticks {
			sig, ok := e.OnBoard(Quote{Time: r[0], Last: r[1], Bid: r[2], Ask: r[3]})
			if e.Err() != nil {
				t.Fatalf("%s %.0f: %v", s.ID, r[0], e.Err())
			}
			if ok {
				decisions++
			}
			if sig.MainSide != 0 {
				main++
			}
			if sig.FallbackSide != 0 {
				fallback++
			}
			if ok && sig.ValidUntil != s.End-3900 || sig.FallbackSide != 0 && sig.FallbackWidth != 200 || ok != (r[7] == 1) || sig.MainSide != int(r[4]) || sig.FallbackSide != int(r[5]) || sig.MainWidth != r[6] {
				mismatches++
				if mismatches <= 12 {
					t.Errorf("%s 判断%.3f: 取得=(%t,%d,%d,%.0f) 研究=(%.0f,%.0f,%.0f,%.0f)", s.ID, r[0], ok, sig.MainSide, sig.FallbackSide, sig.MainWidth, r[7], r[4], r[5], r[6])
				}
			}
		}
	}
	t.Logf("%dデイ・判断%d・主%d・補完%d、不一致%d", days, decisions, main, fallback, mismatches)
	if days != 45 || decisions != 15530 || main != 634 || fallback != 2743 {
		t.Fatal("検証件数不足")
	}
}

// TestPublicationBoundary は名目公開時計、実受信時計、量の完結と予約取消を検査します。
//
// 引数: t(*testing.T)。返り値: なし。同じ原行・修正前の判断を後から取り直しません。
func TestPublicationBoundary(t *testing.T) {
	const start = 10000.
	e := New("日中", "同限月", start, start+25200)
	first := Bar{Time: start, Open: 100, High: 105, Low: 95, Close: 102, Volume: 200, Received: start + 121}
	next := first
	next.Time += 60
	next.Received = start + 179
	e.Candles(1, []Bar{first, next})
	for _, entry := range []struct {
		delta         float64
		valid, cancel bool
	}{{119, false, true}, {120, false, true}, {121, false, true}, {179, false, true}, {180, true, false}, {181, false, false}, {240, false, true}} {
		at := start + entry.delta
		signal, ok := e.OnBoard(Quote{Time: at, Received: at, Last: 100, Bid: 95, Ask: 105})
		if ok != entry.valid || signal.CancelPending != entry.cancel || e.Err() != nil {
			t.Fatalf("開始+%.0fの判断=%t、取消=%t、指標=%v", entry.delta, ok, signal.CancelPending, e.Err())
		}
		if ok && e.minutes[len(e.minutes)-1].VolumeKnown {
			t.Fatal("出来高未完結を既知にしました")
		}
	}
}

// TestRepeatedClosedBar は同値の再送と内容が変化した確定足を区別します。
//
// 引数: t(*testing.T)。返り値: なし。再送は初回の知得時計を変えず、矛盾は原因を返します。
func TestRepeatedClosedBar(t *testing.T) {
	for _, width := range []int{1, 5} {
		for _, changed := range []string{"値", "量", "完結"} {
			e := New("日中", "限月", 10000, 35200)
			candle := Bar{Time: 10000, Open: 100, High: 105, Low: 90, Close: 100, Volume: 12, VolumeKnown: true, Received: 10400}
			e.Candles(width, []Bar{candle})
			candle.Received += 30
			e.Candles(width, []Bar{candle})
			table := e.one
			if width == 5 {
				table = e.five
			}
			if e.Err() != nil || table[candle.Time].Received != 10400 {
				t.Fatal("同値の再配信で最初の時刻が失われました")
			}
			switch changed {
			case "値":
				candle.Close++
			case "量":
				candle.Volume++
			case "完結":
				candle.VolumeKnown = false
			}
			e.Candles(width, []Bar{candle})
			sig, ok := e.OnBoard(Quote{Time: 10500, Last: 100, Bid: 95, Ask: 105})
			if e.Err() == nil || ok || !sig.CancelPending {
				t.Fatalf("%d分足の%s変更を検知しませんでした", width, changed)
			}
		}
	}
}

// TestLastCandidateClock は研究で出生が定義された最終時刻の厳密な開区間を検査します。
//
// 引数: t(*testing.T)。返り値: なし。締切後まで主・補完の要求を延期しません。
func TestLastCandidateClock(t *testing.T) {
	const start = 10000.
	const end = start + 25200
	const limit = end - 3900
	e := New("日中", "限月", start, end)
	for _, at := range []float64{limit - 180, limit - 120} {
		e.Candles(1, []Bar{{Time: at, Open: 100, High: 100, Low: 100, Close: 100}})
	}
	before, ok := e.OnBoard(Quote{Time: limit - 60, Last: 100, Bid: 95, Ask: 105})
	if !ok || before.ValidUntil != limit {
		t.Fatalf("最終有効分の期限 %.0f", before.ValidUntil)
	}
	for _, at := range []float64{limit, limit + 30} {
		expired, ok := e.OnBoard(Quote{Time: at, Last: 100, Bid: 95, Ask: 105})
		if ok || !expired.CancelPending {
			t.Fatal("14:40以降に判断又は予約維持")
		}
	}
}
