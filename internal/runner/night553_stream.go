package runner

import (
	"fmt"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
)

type nightInput struct {
	quote night553.Quote
	board controller.Board
	id    int64
}

type nightStream struct {
	base        *night553.Base
	addon       *night553.Addon
	mp          *night553MP
	open, start time.Time
	next, end   int64
	rows        map[int64][]nightInput
	symbols     map[string]string
	minutes     map[string]time.Time
	settled     time.Time // 両市場の1分足を取得済みのスナップショット時刻。
}

// nightConfigured は全場指定と時間枠を含めて553の準備の要否を判定する。
//
// 引数は設定 cfg（config.Config）。返り値は553を使う場合に真（bool）。
func nightConfigured(cfg config.Config) bool {
	for _, w := range cfg.MethodWindows() {
		if w.Session == "Night" && w.Method == "NIGHT_553" {
			return true
		}
	}
	return false
}

// newNightStream は商品別の注文端末にも同一の両ラージ観測器を作る。
//
// 引数は cfg（config.Config）、plan（schedule.Plan）、日経限月 symbol（string）。
// 返り値は当夜の観測器（*nightStream）と日経前史の準備結果（error）。
func newNightStream(cfg config.Config, plan schedule.Plan, symbol string) (*nightStream, error) {
	open := nightUSOpen(plan.Start)
	mp, err := newNight553MP(cfg, plan, symbol)
	if err != nil {
		return nil, err
	}
	return &nightStream{base: night553.NewBase(plan.Start, open), addon: night553.NewAddon(plan.Start, open), mp: mp, start: plan.Start, open: open,
		next: plan.Start.Unix(), end: plan.End.Unix(), rows: map[int64][]nightInput{}, symbols: map[string]string{"NK225": symbol}, minutes: map[string]time.Time{}}, nil
}

// candles は受領済みの当場の確定足を両指数と日経の仮想口座へ渡す。
//
// 引数は足 b（candleBundle）、知得時刻 at（time.Time）、履歴暖機 historical（bool）。返り値はなし。
func (n *nightStream) candles(b candleBundle, at time.Time, historical bool) {
	for _, ref := range []string{"NK225", "TOPIX"} {
		data := b.One[ref]
		last := n.minutes[ref]
		for _, bar := range data.Data {
			end := bar.Time.Add(time.Minute)
			if !bar.Closed || bar.Time.Before(n.start) || !bar.Time.After(last) || end.After(at) || end.After(data.Snapshot.AsOf) {
				continue
			}
			n.base.AddMinute(night553.Instrument(ref), bar)
			if bar.Time.After(n.minutes[ref]) {
				n.minutes[ref] = bar.Time
			}
		}
	}
	if left, right := b.One["NK225"].Snapshot.AsOf, b.One["TOPIX"].Snapshot.AsOf; !left.IsZero() && !right.IsZero() {
		if right.Before(left) {
			left = right
		}
		if left.After(n.settled) {
			n.settled = left
		}
	}
	n.mp.candles(1, b.One["NK225"], at, historical)
	n.mp.candles(5, b.Five["NK225"], at, historical)
}

// book は秒内の配信順と原行を保持し、二市場を同じ秒の中で比較できるようにする。
//
// 引数は市場 ref（string）、生板 b（controller.Board）、価格時刻 at（time.Time）、原行 id（int64）。
// 返り値は限月の混在がある場合のエラー（error）。
func (n *nightStream) book(ref string, b controller.Board, at time.Time, id int64) error {
	t := at.Unix()
	if t >= n.end || at.Before(n.start) {
		return nil
	}
	if symbol := n.symbols[ref]; symbol != "" && b.Symbol != "" && symbol != b.Symbol {
		return fmt.Errorf("553の%sラージ限月が変わりました", ref)
	}
	if b.Symbol != "" {
		n.symbols[ref] = b.Symbol
	}
	q := night553.Quote{At: at.Truncate(time.Second), Product: night553.Instrument(ref), Bid: b.Buy1.Price, Ask: b.Sell1.Price, BidSize: b.Buy1.Qty, AskSize: b.Sell1.Qty, Price: b.CurrentPrice, Volume: b.TradingVolume}
	row := nightInput{q, b, id}
	if t < n.next {
		// 締めた秒の新規通知は再発行せず、遅着した同一価格秒の物理行も後続特徴に渡す。
		return n.observeRow(row)
	}
	n.rows[t] = append(n.rows[t], row)
	return nil
}

// observeRow は原板を商品の順序どおり仮想口座と両入口へ反映する。
//
// 引数は価格・数量・時刻を持つ row（nightInput）。返り値は指標の異常（error）。
func (n *nightStream) observeRow(row nightInput) error {
	if row.quote.Product == night553.NK225 {
		if err := n.mp.observe(row.board, n.base); err != nil {
			return err
		}
	}
	n.base.ObserveBook(row.quote, row.board)
	n.addon.ObserveBook(row.quote, row.board)
	return nil
}

// drain は指定秒までの原行を順に適用し、同秒の候補を一括して口座へ渡す。
//
// 引数は確定上限 until（time.Time）と口座側受信関数 apply（func）。nil は注文しない履歴暖機。
// 返り値は原行更新または口座でのエラー（error）。
func (n *nightStream) drain(until time.Time, apply func(time.Time, []night553.Quote, []night553.Signal, []night553.Signal, []night553.Signal, int64) error) error {
	for end := min(until.Unix(), n.end-1); n.next <= end; n.next++ {
		at := time.Unix(n.next, 0).In(n.start.Location())
		var quotes []night553.Quote
		var id int64
		for _, row := range n.rows[n.next] {
			q := row.quote
			if err := n.observeRow(row); err != nil {
				return err
			}
			if q.Bid > 0 && q.Ask > q.Bid {
				quotes = append(quotes, q)
			}
			id = row.id
		}
		delete(n.rows, n.next)
		extra := n.addon.SignalsAt(at)
		// 暖機でも基準枝の時計は進め、売買依頼を発行するのはライブ受信以後だけとする。
		all := n.base.SignalsAt(at, true)
		if apply != nil {
			prior := all
			for _, sig := range all {
				if sig.Source == "米後379逆張り" {
					prior = n.base.SignalsAt(at, false)
					break
				}
			}
			if err := apply(at, quotes, all, prior, extra, id); err != nil {
				return err
			}
		}
	}
	return nil
}
