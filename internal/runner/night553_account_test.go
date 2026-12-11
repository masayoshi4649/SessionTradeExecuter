package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// shared553App は商品別の模擬運転器を同じ夜・同じ共有SQLiteへ接続します。
//
// 引数はt（*testing.T）、発注商品product・共有先dir（string）、判断時計at（time.Time）。返り値は運転器と商品状態。
func shared553App(t *testing.T, product, dir string, at time.Time) (*app, *marketRuntime) {
	t.Helper()
	ref := config.Reference(product)
	a, m, _, _ := integrationApp(t, ref, true)
	a.cfg.Products["NK225mini"] = config.Product{Tick: 5, PointValue: 100}
	point := a.cfg.Products[product].PointValue
	a.cfg.Windows = nil
	a.cfg.Markets = map[string]config.Market{ref: {Enabled: true, Product: product, CoreQuantity: 1, ExtraQuantity: 1, MaxPerSide: 1}}
	manager, err := execution.Open(filepath.Join(a.cfg.Root, "553-ログ"), filepath.Join(a.cfg.Root, "商品553.sqlite"), true, product, point, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	m.Manager = manager
	start := at.Add(-time.Hour)
	a.plan = schedule.Plan{ID: at.Format("2006-01-02") + "_Night", Kind: "Night", Start: start, End: start.Add(13 * time.Hour), ForceClose: start.Add(12*time.Hour + 45*time.Minute), USOpen: at.Add(2 * time.Second)}
	a.view.Session.StartsAt = start
	m.Saved.Namespace = "553-" + product
	m.Saved.Plan = a.plan
	m.Saved.Contract = controller.Future{FutureCode: product, Symbol: "contract-" + product}
	params, err := strategy.ParametersForMethod(ref, "Night", "NIGHT_553")
	if err != nil {
		t.Fatal(err)
	}
	session := strategy.Session{ID: a.plan.ID, Kind: "Night", Start: seconds(start), End: seconds(a.plan.End), ForceClose: seconds(a.plan.ForceClose)}
	m.Portfolio, err = strategy.New(strategy.Config{Namespace: m.Saved.Namespace, Reference: ref, Product: product, CoreQuantity: 1, ExtraMaxQuantity: 1, Cap: 1, LargeTick: a.cfg.Products[ref].Tick, PointValue: point, Parameters: params}, session)
	if err != nil {
		t.Fatal(err)
	}
	m.Saved.Signature = a.cfg.Signature()
	a.nightLedger, err = openNightLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.nightLedger.db.Close() })
	if err = a.bindNight(&prepared{Plan: a.plan, Night: &nightStream{open: a.plan.USOpen}}); err != nil {
		t.Fatal(err)
	}
	return a, m
}

// shared553State は別接続から見た永続化済みの枠を読みます。
//
// 引数はt（*testing.T）、a（*app）。返り値は一夜の共有状態。
func shared553State(t *testing.T, a *app) nightAccount {
	t.Helper()
	var got nightAccount
	if err := a.nightLedger.change(func(s *nightAccount) error { got = *s; return nil }); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestNight553FiveProductReservation は全5商品が同時に動いた場合の指数ごとの共有一枚枠を検査します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553FiveProductReservation(t *testing.T) {
	for _, ref := range []night553.Instrument{night553.NK225, night553.TOPIX} {
		t.Run(string(ref), func(t *testing.T) {
			now := time.Now().Truncate(time.Second)
			dir := t.TempDir()
			start, result := make(chan struct{}), make(chan error, 5)
			var workers []*app
			signals := []night553.Signal{{At: now, Product: ref, Side: 1, Source: "米寄り432単純IFD"}}
			for _, product := range []string{"NK225", "NK225mini", "NK225micro", "TOPIX", "TOPIXmini"} {
				a, _ := shared553App(t, product, dir, now)
				workers = append(workers, a)
				go func() { <-start; result <- a.nightSecond(now, nil, signals, signals, nil, 1) }()
			}
			close(start)
			for range workers {
				if err := <-result; err != nil {
					t.Fatal(err)
				}
			}
			// ----------------------------------------
			s := shared553State(t, workers[0])
			count := 0
			for _, a := range workers {
				code, _ := a.cfg.Selected()
				m := a.markets[code]
				count += len(m.Saved.Queue)
				if len(m.Saved.Queue) > 0 && (!s.owns(m) || night553.Instrument(code) != ref || s.OrderProduct != m.Portfolio.Config.Product || m.Saved.Queue[0].Signal.Quantity != 1) {
					t.Fatalf("共有予約と実商品の不一致 %s %+v", code, s)
				}
			}
			if count != 1 || s.Policy.Pending == nil {
				t.Fatalf("5商品で予約が%d件", count)
			}
		})
	}
}

// TestNight553TOPIXWallAcrossProducts は同じ指数の別商品が同一秒を逆順に再受信しても、保有中の利益保護を重複判定しないことを確認します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553TOPIXWallAcrossProducts(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	dir := t.TempDir()
	a, m := shared553App(t, "TOPIXmini", dir, now)
	other, pm := shared553App(t, "TOPIX", dir, now)
	sig := []night553.Signal{{At: now, Product: night553.TOPIX, Side: 1, Source: "米前逆張り"}}
	if err := a.nightSecond(now, nil, sig, sig, nil, 1); err != nil {
		t.Fatal(err)
	}
	enter := now.Add(time.Second)
	s := m.Saved.Queue[0].Signal
	f := strategy.Fill{SignalID: s.ID, ExecutionID: "試験新規", HoldID: "所有玉", Quantity: 1, Price: 3000, Time: seconds(enter)}
	if err := m.Portfolio.OnFill(f); err != nil {
		t.Fatal(err)
	}
	if err := a.nightFill(m, f); err != nil {
		t.Fatal(err)
	}
	if err := m.Portfolio.OnOrderDone(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.nightCancellation(m); err != nil {
		t.Fatal(err)
	}
	// ----------------------------------------
	peak := enter.Add(time.Second)
	book := func(price float64, at time.Time) []night553.Quote {
		return []night553.Quote{{Product: night553.TOPIX, At: at, Bid: price, Ask: price + .5}}
	}
	if err := a.nightSecond(peak, book(3012, peak), nil, nil, nil, 2); err != nil {
		t.Fatal(err)
	}
	if err := other.bindNight(&prepared{Plan: other.plan, Night: &nightStream{open: other.plan.USOpen}}); err != nil {
		t.Fatal(err)
	}
	if err := other.nightSecond(peak, book(3002, peak), nil, nil, nil, 3); err != nil {
		t.Fatal(err)
	}
	if s := shared553State(t, other); s.Policy.ExitReason != "" || len(pm.Saved.Queue) != 0 {
		t.Fatal("別商品が同秒の再受信を反落として処理しました")
	}
	protect := peak.Add(time.Second)
	if err := a.nightSecond(protect, book(3005, protect), nil, nil, nil, 4); err != nil {
		t.Fatal(err)
	}
	if len(m.Saved.Queue) != 2 {
		t.Fatal("所有商品の保護返済がありません")
	}
	closeOrder := m.Saved.Queue[1].Signal
	exit := protect.Add(time.Second)
	f = strategy.Fill{SignalID: closeOrder.ID, ExecutionID: "試験返済", Quantity: 1, Price: 3004, Time: seconds(exit), Closed: closeOrder.Targets}
	if err := m.Portfolio.OnFill(f); err != nil {
		t.Fatal(err)
	}
	if err := a.nightFill(m, f); err != nil {
		t.Fatal(err)
	}
	// 先に起動していたTOPIXラージだけが、ミニTOPIXの保護後に元壁到達の板を受ける。
	hit := exit.Add(time.Second)
	if err := other.nightSecond(hit, book(3015, hit), nil, nil, nil, 5); err != nil {
		t.Fatal(err)
	}
	st := shared553State(t, a)
	if st.Policy.Wall == nil || !st.Policy.Wall.Hit.Equal(hit) || st.Owner != "" {
		t.Fatal("保護返済後のTOPIX元壁を別商品から追跡できません")
	}
}

// TestNight553LargeBoardAlsoFeedsReference はラージ発注待ちの実商品気配を参照板と約定に使うことを確認します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553LargeBoardAlsoFeedsReference(t *testing.T) {
	for _, ref := range []string{"NK225", "TOPIX"} {
		t.Run(ref, func(t *testing.T) {
			now := time.Now()
			signalAt := now.Truncate(time.Second).Add(-2 * time.Second)
			a, m := shared553App(t, ref, t.TempDir(), signalAt)
			a.symbols = map[string]string{m.Saved.Contract.Symbol: ref}
			a.lastHandled = map[string]time.Time{}
			a.night.start, a.night.end, a.night.next = a.plan.Start, a.plan.End.Unix(), now.Unix()
			a.night.symbols = map[string]string{}
			a.night.rows = map[int64][]nightInput{}
			notes := []night553.Signal{{At: signalAt, Product: night553.Instrument(ref), Side: 1, Source: "米寄り432単純IFD"}}
			if err := a.nightSecond(signalAt, nil, notes, notes, nil, 1); err != nil {
				t.Fatal(err)
			}
			b := controller.Board{Symbol: m.Saved.Contract.Symbol, CurrentPrice: 3200, CurrentPriceTime: now.Format(time.RFC3339Nano), Buy1: controller.Level{Price: 3200, Qty: 3}, Sell1: controller.Level{Price: 3210, Qty: 4}}
			if err := a.onBoard(context.Background(), feedEvent{At: now, Kind: "板", Board: b}); err != nil {
				t.Fatal(err)
			}
			st := shared553State(t, a)
			if len(a.night.rows[now.Unix()]) != 1 || len(m.Saved.Queue) != 0 || st.Policy.Holding == nil || st.Policy.EntryPrice != 3210 || len(m.Manager.Positions()) != 1 {
				t.Fatalf("一枚のラージ板の入力と約定が不一致 板行%d 待機%d 建玉%d 建値%.2f", len(a.night.rows[now.Unix()]), len(m.Saved.Queue), len(m.Manager.Positions()), st.Policy.EntryPrice)
			}
		})
	}
}

// TestNight553AdapterReservation は二端末が同時に全く同じ通知を見たときと未確定予約の再起動後を検証します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553AdapterReservation(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().Truncate(time.Second)
	nk, nm := shared553App(t, "NK225mini", dir, at)
	tp, tm := shared553App(t, "TOPIXmini", dir, at)
	base := []night553.Signal{{At: at, Product: night553.NK225, Side: 1, Source: "価格板258"}, {At: at, Product: night553.TOPIX, Side: -1, Source: "米前逆張り"}}
	ready := make(chan struct{})
	done := make(chan error, 2)
	for _, a := range []*app{nk, tp} {
		go func() { <-ready; done <- a.nightSecond(at, nil, base, base, nil, 1) }()
	}
	close(ready)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	state := shared553State(t, nk)
	if state.Policy.Pending == nil || state.Policy.Pending.Product != night553.TOPIX || state.Owner != tm.Saved.Namespace || len(tm.Saved.Queue) != 1 || len(nm.Saved.Queue) != 0 || state.Policy.AcquiredBeforeUS {
		t.Fatalf("同秒の二商品予約が不正 %+v、待ち列 %d/%d", state, len(tm.Saved.Queue), len(nm.Saved.Queue))
	}
	// ----------------------------------------
	// 約定・取消未確定のまま所有端末のSQLite接続を開き直します。
	if err := tp.nightLedger.db.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	tp.nightLedger, err = openNightLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	tp.nightOrder, tp.nightTracked = "", false
	if err = tp.bindNight(&prepared{Plan: tp.plan, Night: &nightStream{open: tp.plan.USOpen}}); err != nil {
		t.Fatal(err)
	}
	if err = tp.nightCancellation(tm); err != nil {
		t.Fatal(err)
	}
	after := at.Add(time.Second)
	sigs := []night553.Signal{{At: after, Product: night553.NK225, Side: 1, Source: "価格板258"}}
	if err = nk.nightSecond(after, nil, sigs, sigs, nil, 2); err != nil {
		t.Fatal(err)
	}
	state = shared553State(t, nk)
	if state.Policy.Pending == nil || state.Owner != tm.Saved.Namespace || len(nm.Saved.Queue) != 0 {
		t.Fatal("未確定予約が再起動で失われました")
	}
	if err = tm.Portfolio.OnOrderDone(state.EntryID); err != nil {
		t.Fatal(err)
	}
	if err = tp.nightCancellation(tm); err != nil {
		t.Fatal(err)
	}
	state = shared553State(t, nk)
	if state.Owner != "" || state.EntryID != "" || state.Policy.Pending != nil || state.Policy.AcquiredBeforeUS || state.Policy.BusyThrough.Before(at.Add(30*time.Second)) {
		t.Fatalf("確定取消後の予約または米前取得が不正 %+v", state)
	}
}

// TestNight553AdapterFills は米寄付き秒までとその直後の実取得を区別し、確定返済でだけ枠を解放します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553AdapterFills(t *testing.T) {
	for _, offset := range []int{0, 1} {
		t.Run(fmt.Sprintf("寄付きから%d秒", offset), func(t *testing.T) {
			dir := t.TempDir()
			at := time.Now().Truncate(time.Second)
			a, m := shared553App(t, "TOPIXmini", dir, at)
			peer, _ := shared553App(t, "NK225mini", dir, at)
			sigs := []night553.Signal{{At: at, Product: night553.TOPIX, Side: 1, Source: "米前逆張り"}}
			if err := a.nightSecond(at, nil, sigs, sigs, nil, 1); err != nil {
				t.Fatal(err)
			}
			if len(m.Saved.Queue) != 1 {
				t.Fatal("新規が予約されません")
			}
			order := m.Saved.Queue[0].Signal
			enter := a.plan.USOpen.Add(time.Duration(offset) * time.Second)
			f := strategy.Fill{SignalID: order.ID, ExecutionID: "新規-1", HoldID: "mini-1", Quantity: 1, Price: 3000, Time: seconds(enter)}
			if err := m.Portfolio.OnFill(f); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := a.nightFill(m, f); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Portfolio.OnOrderDone(order.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.nightCancellation(m); err != nil {
				t.Fatal(err)
			}
			state := shared553State(t, peer)
			if state.Policy.Pending != nil || state.Policy.Holding == nil || state.Policy.AcquiredBeforeUS != (offset == 0) || state.Policy.PostEligible() != (offset != 0) || len(state.Fills) != 1 {
				t.Fatalf("米寄りをまたぐ実取得が不正 %+v", state)
			}
			// ----------------------------------------
			hit := enter.Add(time.Second)
			quote := night553.Quote{At: hit, Product: night553.TOPIX, Bid: 3015, Ask: 3015.5}
			if err := a.nightSecond(hit, []night553.Quote{quote}, nil, nil, nil, 2); err != nil {
				t.Fatal(err)
			}
			if s := shared553State(t, peer); s.Policy.Holding == nil || s.Owner != m.Saved.Namespace || len(m.Saved.Queue) != 2 {
				t.Fatal("返済依頼時点の拘束または依頼が不正")
			}
			out := m.Saved.Queue[1].Signal
			if out.Action != "close" || out.Quantity != 1 {
				t.Fatalf("返済依頼 %+v", out)
			}
			when := hit.Add(time.Second)
			x := strategy.Fill{SignalID: out.ID, ExecutionID: "返済-1", Quantity: 1, Price: 3015, Time: seconds(when), Closed: out.Targets}
			if err := m.Portfolio.OnFill(x); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := a.nightFill(m, x); err != nil {
					t.Fatal(err)
				}
			}
			state = shared553State(t, peer)
			if state.Policy.Holding != nil || state.Owner != "" || len(state.Fills) != 2 || !state.Policy.BusyThrough.Equal(when) {
				t.Fatalf("実返済で枠・約定履歴が不整合 %+v", state)
			}
		})
	}
}

// TestNight553AdapterDifferentFeeds は各端末が自分の商品だけに通知を見た同秒でも一枚枠を二重取得しないことを検査します。
//
// 引数はt（*testing.T）。返り値なし。
func TestNight553AdapterDifferentFeeds(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().Truncate(time.Second)
	nk, nm := shared553App(t, "NK225mini", dir, at)
	tp, tm := shared553App(t, "TOPIXmini", dir, at)
	start := make(chan struct{})
	done := make(chan error, 2)
	for product, terminal := range map[night553.Instrument]*app{night553.NK225: nk, night553.TOPIX: tp} {
		go func() {
			signals := []night553.Signal{{At: at, Product: product, Side: 1, Source: "米寄り432単純IFD"}}
			<-start
			done <- terminal.nightSecond(at, nil, signals, signals, nil, 3)
		}()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	s := shared553State(t, nk)
	if len(nm.Saved.Queue)+len(tm.Saved.Queue) != 1 || s.Policy.Pending == nil || s.Owner == "" {
		t.Fatalf("同秒の個別通知で二重または未予約 %+v", s)
	}
	winner := nm
	if len(tm.Saved.Queue) == 1 {
		winner = tm
	}
	if s.Owner != winner.Saved.Namespace || s.EntryID != winner.Saved.Queue[0].Signal.ID || string(s.Policy.Pending.Product) != winner.Reference {
		t.Fatalf("商品別待ち列と共有予約の所有が不一致 %+v", s)
	}
}
