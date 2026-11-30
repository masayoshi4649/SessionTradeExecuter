package runner

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// rcRunner は共通の模擬controllerとSQLite運転器を指定商品のRC20系手法に接続します。
//
// 引数: t(*testing.T)は報告先、product・method(string)は発注商品と手法、cap(int)は商品上限、
// untilEnd(time.Duration)は現在から場末までの時間です。
// 返り値: *app, *marketRuntime, *atomic.Int32, time.Time は運転器、口座、外向き送信数、現在時刻です。
func rcRunner(t *testing.T, product, method string, cap int, untilEnd time.Duration) (*app, *marketRuntime, *atomic.Int32, time.Time) {
	t.Helper()
	a, m, calls, now := integrationApp(t, "NK225", true)
	a.cfg.Products["NK225mini"] = config.Product{Tick: 5, PointValue: 100}
	quantity := max(1, cap/2)
	a.cfg.Markets["NK225"] = config.Market{Enabled: true, Product: product, CoreQuantity: quantity, ExtraQuantity: quantity, MaxPerSide: cap}
	a.cfg.Methods.Day = method
	a.plan.Kind, a.plan.ID = "Day", now.Format("2006-01-02")+"_Day"
	a.plan.End = now.Add(untilEnd)
	a.plan.Start = a.plan.End.Add(-7 * time.Hour)
	a.plan.ForceClose = a.plan.End.Add(-15 * time.Minute)
	a.view.Session = &controller.Session{Name: "day", Exchange: 23, StartsAt: a.plan.Start, SendFrom: a.plan.Start, SendUntil: a.plan.End, EndsAt: a.plan.End}
	m.Saved.Plan = a.plan
	m.Saved.Contract = controller.Future{FutureCode: product, Symbol: product + "-期限内"}
	portfolio, err := a.newSlotPortfolio(m, a.plan, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	m.Portfolio = portfolio

	// ----------------------------------------
	root := t.TempDir()
	manager, err := execution.Open(filepath.Join(root, "約定"), filepath.Join(root, product+".sqlite"), true, product, a.cfg.Products[product].PointValue, cap)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	m.Manager = manager
	rcRunnerQuote(a, "NK225", "NK225-期限内", now, 69990, 70000)
	if product != "NK225" {
		rcRunnerQuote(a, product, m.Saved.Contract.Symbol, now, 70005, 70010)
	}
	delete(a.quotes, "TOPIX")
	return a, m, calls, now
}

// rcRunnerQuote は各商品の個別の鮮度と最良気配を更新します。
//
// 引数: a(*app)、code,symbol(string)、at(time.Time)、bid,ask(float64)。返り値: なし。
func rcRunnerQuote(a *app, code, symbol string, at time.Time, bid, ask float64) {
	a.quotes[code] = quote{Board: controller.Board{Symbol: symbol, CurrentPrice: bid, CurrentPriceTime: at.Format(time.RFC3339Nano),
		Buy1: controller.Level{Price: bid, Qty: 5}, Sell1: controller.Level{Price: ask, Qty: 5}}, Received: at}
}

// queueRC20Buy はRC20へ当時の主と次の正常板を与え、未送信キューまで保存します。
//
// 引数: t(*testing.T)、a(*app)、m(*marketRuntime)、now(time.Time)。返り値: strategy.Signal は取得依頼です。
func queueRC20Buy(t *testing.T, a *app, m *marketRuntime, now time.Time) strategy.Signal {
	t.Helper()
	q := a.quotes["NK225"]
	at := seconds(now)
	o := strategy.Observation{Reference: "NK225", Time: at - 1, Received: at - 1, Index: 1, QuoteOK: true,
		Bid: q.Board.Buy1.Price, Ask: q.Board.Sell1.Price, RC20: strategy.RC20Decision{MainSide: 1, MainWidth: 200}}
	stage, err := m.Portfolio.Observe(o, true)
	if err != nil || len(stage) != 0 {
		t.Fatal("判断行で即時約定", stage, err)
	}
	o.Time, o.Received, o.Index, o.RC20 = at, at, 2, strategy.RC20Decision{}
	stage, err = m.Portfolio.Observe(o, true)
	if err != nil || len(stage) != 1 || stage[0].Quantity != 1 {
		t.Fatal("取得板の一枚依頼", stage, err)
	}
	if err = a.enqueue(m, stage, 2, now); err != nil {
		t.Fatal(err)
	}
	return stage[0]
}

// TestRC20DryRunUsesProductAndOwnedLot は日経3商品の既定上限で、選択商品の1枚の約定、対象ID、損益と手数料を照合します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20DryRunUsesProductAndOwnedLot(t *testing.T) {
	for _, item := range []struct {
		product                      string
		cap                          int
		entry, exit, multiplier, fee float64
	}{
		{"NK225", 2, 70000, 70210, 1000, 275},
		{"NK225mini", 1, 70010, 70205, 100, 38},
		{"NK225micro", 20, 70010, 70205, 10, 11},
	} {
		t.Run(item.product, func(t *testing.T) {
			a, m, calls, now := rcRunner(t, item.product, "NK225_RC20_POINTS", item.cap, 3*time.Hour)
			queueRC20Buy(t, a, m, now)
			if reason := a.entryBlockReason(m, now); reason != "" {
				t.Fatal("注文が許可されない", reason)
			}
			if err := a.dispatch(context.Background(), m, now); err != nil {
				t.Fatal(err)
			}
			lots := m.Manager.Positions()
			if len(lots) != 1 || lots[0].Product != item.product || lots[0].ContractSymbol != m.Saved.Contract.Symbol ||
				lots[0].Quantity != 1 || lots[0].Price != item.entry || m.Portfolio.Core.Position.Average != item.entry {
				t.Fatal("発注商品の売気配で一枚を取得できません", lots)
			}
			restoreRuntime(t, m)
			// 商品上限に余裕がある場合も、保有中の反対売買の候補を新規予約しません。
			observation := strategy.Observation{Reference: "NK225", Time: seconds(now.Add(time.Second)), Received: seconds(now.Add(time.Second)), Index: 3,
				QuoteOK: true, Bid: 70000, Ask: 70010, RC20: strategy.RC20Decision{MainSide: -1, MainWidth: 200}}
			if out, err := m.Portfolio.Observe(observation, true); err != nil || len(out) != 0 || m.Portfolio.RC20.Reservation != nil {
				t.Fatal("1枚の保有中に新規を予約しました", out, err)
			}

			// ----------------------------------------
			at := now.Add(2 * time.Second)
			rcRunnerQuote(a, "NK225", "NK225-期限内", at, 70210, 70220)
			if item.product != "NK225" {
				rcRunnerQuote(a, item.product, m.Saved.Contract.Symbol, at, 70205, 70210)
			}
			q := a.quotes["NK225"].Board
			out, err := m.Portfolio.Observe(strategy.Observation{Reference: "NK225", Time: seconds(at), Received: seconds(at), Index: 4,
				QuoteOK: true, Bid: q.Buy1.Price, Ask: q.Sell1.Price}, true)
			if err != nil || len(out) != 1 || len(out[0].Targets) != 1 || out[0].Targets[0].ID != lots[0].HoldID {
				t.Fatal("固定利確の所有ID", out, err)
			}
			if err = a.enqueue(m, out, 4, at); err != nil {
				t.Fatal(err)
			}
			if err = a.dispatch(context.Background(), m, at); err != nil {
				t.Fatal(err)
			}
			records := m.Manager.Records()
			if len(records) != 2 || records[1].Product != item.product || records[1].Price != item.exit || records[1].Quantity != 1 ||
				records[1].PnL != (item.exit-item.entry)*item.multiplier || records[0].Fee != item.fee || records[1].Fee != item.fee || len(records[1].Closed) != 1 ||
				records[1].Closed[0].HoldID != lots[0].HoldID || len(m.Manager.Positions()) != 0 || calls.Load() != 0 {
				t.Fatalf("実商品返済・無保有・通信回数 %v %d", records, calls.Load())
			}
		})
	}
}

// TestRC20DryRunSubmissionDeadline は許可取得後に予約又は場末期限を跨いでも送らないことを検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20DryRunSubmissionDeadline(t *testing.T) {
	for _, item := range []struct {
		name      string
		end, wait time.Duration
	}{
		{"元の判断から30秒", 3 * time.Hour, 29 * time.Second}, {"場末予約禁止", 16*time.Minute + time.Second, time.Second},
	} {
		t.Run(item.name, func(t *testing.T) {
			a, m, calls, now := rcRunner(t, "NK225mini", "NK225_RC20", 1, item.end)
			s := queueRC20Buy(t, a, m, now)
			a.submissionClock = func(time.Time) time.Time { return now.Add(item.wait) }
			if err := a.dispatch(context.Background(), m, now); err != nil {
				t.Fatal(err)
			}
			if len(m.Manager.Records()) != 0 || len(m.Manager.Orders()) != 0 || calls.Load() != 0 || len(m.Saved.Queue) != 0 || !m.Portfolio.Orders[s.ID].Done {
				t.Fatal("期限後の発注・予約残留", m.Manager.Orders(), m.Saved.Queue)
			}
		})
	}
}

// TestRC20DryRunSessionClose はラージ原行が届かない場末も時計がminiの所有玉を返済することを検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20DryRunSessionClose(t *testing.T) {
	a, m, calls, now := rcRunner(t, "NK225mini", "NK225_RC20", 1, 16*time.Minute+3*time.Second)
	queueRC20Buy(t, a, m, now)
	if err := a.dispatch(context.Background(), m, now); err != nil {
		t.Fatal(err)
	}
	lots := m.Manager.Positions()
	if len(lots) != 1 {
		t.Fatal("場末対象の取得に失敗", lots)
	}
	requestAt := m.Saved.Plan.End.Add(-16 * time.Minute)
	a.nextStatus = now.Add(time.Hour)
	if err := a.tick(context.Background(), requestAt); err != nil {
		t.Fatal(err)
	}
	if len(m.Manager.Records()) != 1 {
		t.Fatal("返済可能秒の前に清算")
	}
	at := requestAt.Add(time.Second)
	rcRunnerQuote(a, "NK225mini", m.Saved.Contract.Symbol, at, 69995, 70000)
	if err := a.tick(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	records := m.Manager.Records()
	if len(records) != 2 || records[1].Price != 69995 || len(records[1].Closed) != 1 ||
		records[1].Closed[0].HoldID != lots[0].HoldID || len(m.Manager.Positions()) != 0 || calls.Load() != 0 {
		t.Fatal("時計による場末清算又は所有", records)
	}
}
