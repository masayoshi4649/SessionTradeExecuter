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

// rcRunner は共通の模擬controllerとSQLite運転器を日経miniのRC20に接続します。
//
// 引数: t(*testing.T)、untilEnd(time.Duration) は現在から場末までの時間です。
// 返り値: *app, *marketRuntime, *atomic.Int32, time.Time は運転器、口座、外向き送信数、現在時刻です。
func rcRunner(t *testing.T, untilEnd time.Duration) (*app, *marketRuntime, *atomic.Int32, time.Time) {
	t.Helper()
	a, m, calls, now := integrationApp(t, "NK225", true)
	a.cfg.Products["NK225mini"] = config.Product{Tick: 5, PointValue: 100}
	a.cfg.Markets["NK225"] = config.Market{Enabled: true, Product: "NK225mini", CoreQuantity: 1, ExtraQuantity: 1, MaxPerSide: 1}
	a.cfg.Methods.Day = "NK225_RC20"
	a.plan.Kind, a.plan.ID = "Day", now.Format("2006-01-02")+"_Day"
	a.plan.End = now.Add(untilEnd)
	a.plan.Start = a.plan.End.Add(-7 * time.Hour)
	a.plan.ForceClose = a.plan.End.Add(-15 * time.Minute)
	a.view.Session = &controller.Session{Name: "day", Exchange: 23, StartsAt: a.plan.Start, SendFrom: a.plan.Start, SendUntil: a.plan.End, EndsAt: a.plan.End}
	m.Saved.Plan = a.plan
	m.Saved.Contract = controller.Future{FutureCode: "NK225mini", Symbol: "mini-期限内"}
	params, err := strategy.ParametersForMethod("NK225", "Day", "RC20")
	if err != nil {
		t.Fatal(err)
	}
	m.Portfolio, err = strategy.New(strategy.Config{Reference: "NK225", Product: "NK225mini", Cap: 1, CoreQuantity: 1, ExtraMaxQuantity: 1,
		LargeTick: 10, PointValue: 100, Parameters: params}, strategy.Session{ID: a.plan.ID, Kind: "Day", Start: seconds(a.plan.Start),
		End: seconds(a.plan.End), ForceClose: seconds(a.plan.ForceClose)})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	manager, err := execution.Open(filepath.Join(root, "約定"), filepath.Join(root, "mini.sqlite"), true, "NK225mini", 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	m.Manager = manager
	rcRunnerQuote(a, "NK225", "ラージ", now, 69990, 70000)
	rcRunnerQuote(a, "NK225mini", m.Saved.Contract.Symbol, now, 70005, 70010)
	delete(a.quotes, "TOPIX")
	return a, m, calls, now
}

// rcRunnerQuote はラージ・miniの個別の鮮度と最良気配を更新します。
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

// TestRC20DryRunUsesMiniAndOwnedLot はラージによる判断とmini約定・対象IDを最終台帳まで検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRC20DryRunUsesMiniAndOwnedLot(t *testing.T) {
	a, m, calls, now := rcRunner(t, 3*time.Hour)
	queueRC20Buy(t, a, m, now)
	if reason := a.entryBlockReason(m, now); reason != "" {
		t.Fatal("注文が許可されない", reason)
	}
	if err := a.dispatch(context.Background(), m, now); err != nil {
		t.Fatal(err)
	}
	lots := m.Manager.Positions()
	if len(lots) != 1 || lots[0].Quantity != 1 || lots[0].Price != 70010 || m.Portfolio.Core.Position.Average != 70010 {
		t.Fatal("mini売気配で一枚の新規約定がない", lots)
	}
	restoreRuntime(t, m)
	at := now.Add(time.Second)
	rcRunnerQuote(a, "NK225", "ラージ", at, 70210, 70220)
	rcRunnerQuote(a, "NK225mini", m.Saved.Contract.Symbol, at, 70205, 70210)
	q := a.quotes["NK225"].Board
	out, err := m.Portfolio.Observe(strategy.Observation{Reference: "NK225", Time: seconds(at), Received: seconds(at), Index: 3,
		QuoteOK: true, Bid: q.Buy1.Price, Ask: q.Sell1.Price}, true)
	if err != nil || len(out) != 1 || len(out[0].Targets) != 1 || out[0].Targets[0].ID != lots[0].HoldID {
		t.Fatal("固定利確の所有ID", out, err)
	}
	if err = a.enqueue(m, out, 3, at); err != nil {
		t.Fatal(err)
	}
	if err = a.dispatch(context.Background(), m, at); err != nil {
		t.Fatal(err)
	}
	records := m.Manager.Records()
	if len(records) != 2 || records[1].Price != 70205 || records[1].Quantity != 1 || len(records[1].Closed) != 1 ||
		records[1].Closed[0].HoldID != lots[0].HoldID || len(m.Manager.Positions()) != 0 || calls.Load() != 0 {
		t.Fatalf("実商品返済・無保有・通信回数 %v %d", records, calls.Load())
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
			a, m, calls, now := rcRunner(t, item.end)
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
	a, m, calls, now := rcRunner(t, 16*time.Minute+3*time.Second)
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
