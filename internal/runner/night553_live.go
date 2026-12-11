package runner

import (
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
)

type nightNotice struct {
	at    time.Time
	extra []night553.Signal
	id    int64
}

// lateNightQuote は既に入口時計を締めた秒の板更新も、実玉の損切り・保護に反映する。
//
// 引数は市場 ref（string）、原板 b（controller.Board）、価格時刻 at（time.Time）、原行 id（int64）。
// 返り値は共有台帳の更新結果（error）。
func (a *app) lateNightQuote(ref string, b controller.Board, at time.Time, id int64) error {
	q := night553.Quote{At: at.Truncate(time.Second), Product: night553.Instrument(ref), Bid: b.Buy1.Price, Ask: b.Sell1.Price}
	return a.nightSecond(at, []night553.Quote{q}, nil, nil, nil, id)
}

// drainLiveNight は返済を各価格秒で進め、1分足APIの到着が遅い場合だけ入口を通知順で待つ。
//
// 引数は実時計 now（time.Time）。返り値は板・共有口座の処理結果（error）。
func (a *app) drainLiveNight(now time.Time) error {
	n := a.night
	err := n.drain(now.Truncate(time.Second).Add(-2*time.Second), func(at time.Time, q []night553.Quote, all, prior, extra []night553.Signal, id int64) error {
		if err := a.nightSecond(at, q, nil, nil, nil, id); err != nil {
			return err
		}
		if at.Before(a.activeAt.Truncate(time.Second)) || now.Sub(at) >= 31*time.Second {
			return nil
		}
		// 分境界の価格構造と米寄り最初の気配には直前までの確定足が必要。
		boundary := at.Equal(at.Truncate(time.Minute))
		opening := !n.open.IsZero() && !at.Before(n.open) && at.Sub(n.open) <= 30*time.Second
		if !boundary && !opening && len(all)+len(prior)+len(extra) == 0 {
			return nil
		}
		if len(a.nightNotices) == 0 && !n.settled.Before(at.Truncate(time.Minute)) {
			return a.nightSecond(at, nil, all, prior, extra, id)
		}
		a.nightNotices = append(a.nightNotices, nightNotice{at, extra, id})
		return nil
	})
	if err != nil {
		return err
	}
	for len(a.nightNotices) > 0 {
		next := a.nightNotices[0]
		if now.Sub(next.at) >= 31*time.Second {
			a.nightNotices = a.nightNotices[1:]
			continue
		}
		if n.settled.Before(next.at.Truncate(time.Minute)) {
			break
		}
		a.nightNotices = a.nightNotices[1:]
		// Baseの参照終端は通知時刻。追加の初回通知は最初に消費した結果を使う。
		if err := a.nightSecond(next.at, nil, n.base.SignalsAt(next.at, true), n.base.SignalsAt(next.at, false), next.extra, next.id); err != nil {
			return err
		}
	}
	return nil
}
