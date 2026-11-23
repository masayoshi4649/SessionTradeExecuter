package strategy

import "testing"

// rcAccount は研究と同じ一枚、日中だけの口座を作ります。
//
// 引数: t(*testing.T)、day(string)、start,end(float64) は場IDと価格時計です。
// 返り値: *Portfolio は設定と外部ルールを検査した口座です。
func rcAccount(t *testing.T, day string, start, end float64) *Portfolio {
	t.Helper()
	params, err := ParametersForMethod("NK225", "Day", "RC20")
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{Reference: "NK225", Product: "NK225mini", Cap: 1, CoreQuantity: 1, ExtraMaxQuantity: 1,
		LargeTick: 10, PointValue: 100, Parameters: params}, Session{ID: day, Kind: "Day", Start: start, End: end, ForceClose: end - 900})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// rcObserve は正常板の売り・買いを分け、人工の199_02結果を同じ原行で渡します。
//
// 引数: t(*testing.T)、p(*Portfolio)、at,bid(float64)、d(RC20Decision)。
// 返り値: *Signal。注文がなければnilです。
func rcObserve(t *testing.T, p *Portfolio, at, bid float64, d RC20Decision) *Signal {
	t.Helper()
	o := Observation{Index: p.LastIndex + 1, Time: at, Received: at, Reference: "NK225", Bid: bid, Ask: bid + 10, QuoteOK: true, RC20: d}
	out, err := p.Observe(o, true)
	if err != nil || len(out) > 1 {
		t.Fatalf("観測 %v: %v %v", o, out, err)
	}
	if len(out) == 0 {
		return nil
	}
	return &out[0]
}

// rcFill は実行器からの約定・注文終了を一件ずつ通知します。
//
// 引数: t(*testing.T)、p(*Portfolio)、s(*Signal)、price(float64)。
// 返り値: なし。約定IDの再通知も毎回照合します。
func rcFill(t *testing.T, p *Portfolio, s *Signal, price float64) {
	t.Helper()
	f := Fill{SignalID: s.ID, ExecutionID: s.ID + "-約定", Quantity: 1, Price: price, Time: s.Time, Fee: 38.5}
	if s.Action == "new" {
		f.HoldID = s.ID + "-建玉"
	} else {
		f.Closed = s.Targets
	}
	if err := p.OnFill(f); err != nil {
		t.Fatal(err)
	}
	if err := p.OnFill(f); err != nil {
		t.Fatal(err)
	}
	if err := p.OnOrderDone(s.ID); err != nil {
		t.Fatal(err)
	}
}

// rcRestart は保存予約・保護床・元価格待ちを実際のJSON経由で復元します。
//
// 引数: t(*testing.T)、p(*Portfolio)。返り値: *Portfolio は復元した口座です。
func rcRestart(t *testing.T, p *Portfolio) *Portfolio {
	t.Helper()
	data, err := p.Dump()
	if err != nil {
		t.Fatal(err)
	}
	next, err := Restore(data)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

// TestRC20ReservationAndCutoff は待機境界、補完、30秒失効、品質取消、引けの注文を照合します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20ReservationAndCutoff(t *testing.T) {
	p := rcAccount(t, "人工_Day", 1000, 26200)
	main := RC20Decision{MainSide: 1, MainWidth: 200}
	fallback := RC20Decision{FallbackSide: -1, FallbackWidth: 200}
	empty := RC20Decision{}
	rcObserve(t, p, 2199, 1000, main)
	rcObserve(t, p, 2200, 1000, fallback)
	if p.RC20.Reservation != nil {
		t.Fatal("待機前の取得又は45分前の補完")
	}
	rcObserve(t, p, 2201, 1000, main)
	p = rcRestart(t, p)
	if s := rcObserve(t, p, 2231, 1000, empty); s != nil || p.RC20.Reservation != nil {
		t.Fatal("30秒境界に取得")
	}
	rcObserve(t, p, 2232, 1000, main)
	if s := rcObserve(t, p, 2233, 1000, RC20Decision{CancelPending: true}); s != nil {
		t.Fatal("品質取消行で取得")
	}
	rcObserve(t, p, 3700, 1000, fallback)
	if s := rcObserve(t, p, 3700, 1000, empty); s != nil {
		t.Fatal("同秒取得")
	}
	s := rcObserve(t, p, 3701, 1000, empty)
	if s == nil || s.Side != -1 || s.ReasonCode != rcFallback {
		t.Fatalf("補完予約 %v", s)
	}
	if s2 := rcObserve(t, p, 3800, 1000, main); s2 != nil {
		t.Fatal("未約定中に追加")
	}
	rcFill(t, p, s, 1000)
	if s2 := rcObserve(t, p, 3900, 1000, main); s2 != nil {
		t.Fatal("保有中に追加")
	}
	s = rcObserve(t, p, 25241, 1000, empty)
	if s == nil || s.ReasonCode != rcSession || s.Targets[0].ID != p.RC20.HoldID {
		t.Fatal("場末返済又は実所有")
	}
	rcFill(t, p, s, 1010)
	rcObserve(t, p, 25242, 1000, main)
	if p.RC20.Reservation != nil {
		t.Fatal("締切後の新規")
	}
}

// TestRC20SourceDeadline は199_02の受付期限を予約、板評価、送信直前まで引き継ぐことを検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20SourceDeadline(t *testing.T) {
	const deadline = 22300
	main := RC20Decision{MainSide: 1, MainWidth: 200, ValidUntil: deadline}
	p := rcAccount(t, "人工_Day", 1000, 26200)
	rcObserve(t, p, deadline-2, 1000, main)
	p = rcRestart(t, p)
	s := rcObserve(t, p, deadline-1, 1000, RC20Decision{})
	if s == nil || s.ValidUntil != deadline {
		t.Fatal("入口固有の期限が発注へ引き継がれない", s)
	}

	// ----------------------------------------
	p = rcAccount(t, "人工_Day", 1000, 26200)
	rcObserve(t, p, deadline-1, 1000, main)
	if s := rcObserve(t, p, deadline, 1000, main); s != nil || p.RC20.Reservation != nil {
		t.Fatal("入口期限で新規取得または再予約")
	}
}

// TestRC20NarrowTrailingAndRestart は反対二回と発動後の元価格待機を実約定と結合します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20NarrowTrailingAndRestart(t *testing.T) {
	p := rcAccount(t, "人工_Day", 1000, 26200)
	buy := RC20Decision{MainSide: 1, MainWidth: 200}
	sell := RC20Decision{MainSide: -1, MainWidth: 200}
	empty := RC20Decision{}
	rcObserve(t, p, 4000, 990, buy)
	s := rcObserve(t, p, 4001, 990, empty)
	rcFill(t, p, s, 1000)
	rcObserve(t, p, 4040, 1150, sell)
	rcObserve(t, p, 4060, 1110, empty)
	if p.RC20.Armed {
		t.Fatal("一回で追尾")
	}
	rcObserve(t, p, 4090, 1080, sell)
	if !p.RC20.Narrow || p.Core.Position.Floor != 30 {
		t.Fatal("狭い床は起動後の80点から50点を引く", p.Core.Position)
	}
	p = rcRestart(t, p)
	rcObserve(t, p, 4091, 1100, empty)
	if s = rcObserve(t, p, 4092, 1050, empty); s != nil || p.RC20.CloseReason != rcProtection {
		t.Fatal("追尾要求と執行を混同")
	}
	s = rcObserve(t, p, 4093, 1040, empty)
	if s == nil || s.ReasonCode != rcProtection {
		t.Fatal("追尾執行", s)
	}
	if err := p.OnOrderRejected(s.ID); err != nil {
		t.Fatal(err)
	}
	s = rcObserve(t, p, 4094, 1040, empty)
	if s == nil || len(s.Targets) != 1 {
		t.Fatal("拒否後の返済が消失")
	}
	rcFill(t, p, s, 1040)
	p = rcRestart(t, p)
	rcObserve(t, p, 4200, 1150, sell)
	if p.RC20.Reservation != nil {
		t.Fatal("元IFD到達前に再開")
	}
	rcObserve(t, p, 4201, 1200, sell)
	if p.RC20.Barrier != nil || p.RC20.Reservation != nil {
		t.Fatal("元価格到達の同秒に再開")
	}
	rcObserve(t, p, 4202, 1150, sell)
	if p.RC20.Reservation == nil {
		t.Fatal("次秒から主入口を再開しなかった")
	}
}

// TestRC20FixedPriority は広い追尾の遅延中も元IFDが生き、二重返済にならないことを照合します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20FixedPriority(t *testing.T) {
	p := rcAccount(t, "人工_Day", 1000, 26200)
	empty := RC20Decision{}
	rcObserve(t, p, 4000, 1000, RC20Decision{MainSide: -1, MainWidth: 200})
	s := rcObserve(t, p, 4001, 1000, empty)
	rcFill(t, p, s, 1000)
	rcObserve(t, p, 4002, 800, empty)
	if !p.RC20.Armed || p.Core.Position.Floor != 30 {
		t.Fatal("売りの広い床")
	}
	rcObserve(t, p, 4003, 960, empty)
	s = rcObserve(t, p, 4004, 1210, empty)
	if s == nil || s.ReasonCode != rcStop {
		t.Fatal("元の損切が追尾に先着", s)
	}
	rcFill(t, p, s, 1220)
	if p.Core.Position.Realized != -22000 || p.RC20.Barrier != nil {
		t.Fatal("固定損切後の収支・待機", p.Core.Position)
	}
}

// TestRC20LateFillAndOwnership は取消と約定が競合した実建玉を固有IDで安全に清算します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20LateFillAndOwnership(t *testing.T) {
	p := rcAccount(t, "人工_Day", 1000, 26200)
	d := RC20Decision{MainSide: 1, MainWidth: 350}
	empty := RC20Decision{}
	rcObserve(t, p, 25237, 1000, d)
	s := rcObserve(t, p, 25238, 1000, empty)
	if s == nil || s.ValidUntil != 25240 {
		t.Fatalf("送信の締切: %v", s)
	}
	if out := p.Flatten(25240, "時限返済"); len(out) != 0 {
		t.Fatal("未取得の玉を返済")
	}
	p = rcRestart(t, p)
	if err := p.OnFill(Fill{SignalID: s.ID, ExecutionID: "遅着", Quantity: 1, Price: 1010, Time: 25241, HoldID: "当起動"}); err != nil {
		t.Fatal(err)
	}
	if err := p.OnOrderDone(s.ID); err != nil {
		t.Fatal(err)
	}
	close := rcObserve(t, p, 25242, 990, empty)
	if close == nil || close.Reason != "時限返済" || len(close.Targets) != 1 || close.Targets[0].ID != "当起動" {
		t.Fatalf("遅着玉返済 %v", close)
	}
	bad := Fill{SignalID: close.ID, ExecutionID: "誤った玉", Quantity: 1, Price: 990, Time: 25242, Closed: []LotTarget{{ID: "他の玉", Quantity: 1}}}
	if err := p.OnFill(bad); err == nil || p.Core.Position.Quantity != 1 {
		t.Fatal("所有が異なる返済で実玉が減った")
	}
	bad.Closed = nil
	if err := p.OnFill(bad); err == nil || p.Core.Position.Quantity != 1 {
		t.Fatal("対象建玉を確認できない返済で実玉が減った")
	}
	rcFill(t, p, close, 990)
	if p.RC20.HoldID != "" || p.Core.Position.Quantity != 0 {
		t.Fatal("時限返済後に保有が残った")
	}
}

// TestRC20TemporaryOutage は一時中断から復旧した口座の予約と遅着約定を検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20TemporaryOutage(t *testing.T) {
	p := rcAccount(t, "人工_Day", 1000, 26200)
	main := RC20Decision{MainSide: 1, MainWidth: 200}
	p.FlattenTemporary(3950, "一時中断")
	rcObserve(t, p, 4000, 990, main)
	p.FlattenTemporary(4000, "一時中断")
	if p.RC20.Reservation != nil || p.RC20.Forced != "" {
		t.Fatal("新規待機の一時取消")
	}
	rcObserve(t, p, 4100, 990, main)
	s := rcObserve(t, p, 4101, 990, RC20Decision{})
	if s == nil {
		t.Fatal("復旧後に新規不可")
	}
	p.FlattenTemporary(4102, "一時中断")
	p = rcRestart(t, p)
	rcFill(t, p, s, 1000)
	close := rcObserve(t, p, 4103, 990, RC20Decision{})
	if close == nil || close.Reason != "一時中断" {
		t.Fatal("未決新規の遅着が返済されない", close)
	}
	rcFill(t, p, close, 990)
	rcObserve(t, p, 4120, 990, main)
	if p.RC20.Reservation == nil {
		t.Fatal("中断で手仕舞った後の新規を永久停止")
	}
}
