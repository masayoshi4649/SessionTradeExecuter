package runner

import (
	"fmt"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// night553MP は試行315の仮想RC20_POINTSを運転し、原行直前の保有で320の反転を判定します。
type night553MP struct {
	f        *strategy.Features
	account  *strategy.Portfolio
	contract string
	line     int
	lastAt   float64
}

// newNight553MP は夜間の実時計で昼の固定ルールを使う、外部に発注しない研究口座を作ります。
//
// 引数はcfg（config.Config）、plan（schedule.Plan）、日経ラージ限月contract（string）。
// 返り値は仮想口座（*night553MP）、指標準備・設定照合エラー（error）。
func newNight553MP(cfg config.Config, plan schedule.Plan, contract string) (*night553MP, error) {
	const method = "RC20_POINTS"
	params, err := strategy.ParametersForMethod("NK225", "Day", method)
	if err != nil {
		return nil, err
	}
	fixed, err := rules.DefaultFor("rc20_points")
	if err != nil {
		return nil, err
	}
	expressions := fixed.Expressions()
	expressions["rc20.cost_pt"] = "10.77"
	session := strategy.Session{ID: plan.ID, Kind: "Day", Start: seconds(plan.Start), End: seconds(plan.End), ForceClose: seconds(plan.End.Add(-10 * time.Minute)), USOpen: seconds(plan.USOpen), ExtraAt: seconds(plan.NKExtra)}
	p, err := strategy.New(strategy.Config{Namespace: "553-仮想315", Reference: "NK225", Product: "NK225mini", CoreQuantity: 1, ExtraMaxQuantity: 1, Cap: 1, LargeTick: 10, PointValue: 100, Parameters: params, RuleExpressions: expressions}, session)
	if err != nil {
		return nil, err
	}
	f, err := strategy.NewFeatures(session, map[string]float64{"NK225": 10, "TOPIX": 0.5}, params.Features)
	if err != nil {
		return nil, err
	}
	f.RCEntry, err = prepareRCEntry(cfg, plan, contract, night553Seed)
	if err != nil {
		return nil, err
	}
	f.RCOnly = true
	return &night553MP{f: f, account: p, contract: contract}, nil
}

// candles は仮想口座の1分・5分足を既存RC20と同じ時計で取り込みます。
//
// 引数は足幅interval、データdata、受領時刻received、過去行フラグhistorical。返り値なし。
func (m *night553MP) candles(interval int, data controller.Candles, received time.Time, historical bool) {
	rcCandleBatch(m.f.RCEntry, interval, data, received, historical)
}

// observe は日経の各物理行で仮想口座を更新し、保有前状態で許されたMPを入口に渡します。
//
// 引数は生板b（controller.Board）、当夜の入口base（*night553.Base）。返り値は指標・台帳の異常（error）。
func (m *night553MP) observe(b controller.Board, base *night553.Base) error {
	m.line++
	clock, err := time.Parse(time.RFC3339Nano, b.CurrentPriceTime)
	if err != nil || b.CurrentPrice <= 0 {
		return nil
	}
	at := seconds(clock)
	if at < m.lastAt || at < m.account.Session.Start || at > m.account.Session.End-900 {
		return nil
	}
	if b.Symbol != m.contract {
		return fmt.Errorf("553の仮想315で日経ラージ限月が不一致 %s", b.Symbol)
	}
	m.lastAt = at
	o, err := m.f.OnBoard(strategy.Board{Reference: "NK225", Time: at, Received: at, Last: b.CurrentPrice, Bid: b.Buy1.Price, Ask: b.Sell1.Price})
	if err != nil {
		return err
	}
	free := m.account.Core.Position.Quantity == 0
	orders, err := m.account.Observe(o, true)
	if err != nil {
		return err
	}
	// ----------------------------------------
	for _, order := range orders {
		if order.Quantity != 1 || !o.QuoteOK {
			return fmt.Errorf("553の仮想315で約定数量または気配が不正")
		}
		price := o.Ask
		if order.Side < 0 {
			price = o.Bid
		}
		fill := strategy.Fill{SignalID: order.ID, ExecutionID: order.ID + "-模擬", Quantity: 1, Price: price, Time: at, Fee: 38.5}
		if order.Action == "new" {
			fill.HoldID = order.ID + "-建玉"
		} else {
			fill.Closed = order.Targets
		}
		if err = m.account.OnFill(fill); err != nil {
			return err
		}
		if err = m.account.OnOrderDone(order.ID); err != nil {
			return err
		}
	}
	if free && o.RC20.MainSide != 0 && o.RC20.MainWidth == 150 {
		base.AddMP(clock, o.RC20.MainSide, m.line)
	}
	return nil
}
