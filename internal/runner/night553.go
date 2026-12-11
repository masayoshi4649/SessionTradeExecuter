package runner

import (
	"fmt"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// uses553 は現在の時間帯に実際に適用されている手法を検査する。
//
// 引数は商品運転 m（*marketRuntime）。返り値は553の適用中か（bool）。
func uses553(m *marketRuntime) bool {
	return m != nil && m.Portfolio != nil && m.Portfolio.Config.Parameters.Method == "NIGHT_553"
}

// bindNight は履歴の世代を切り替えても同じ夜の共有枠・壁を再利用する。
//
// 引数は準備結果 p（*prepared）。返り値は当夜の台帳接続状態（error）。
func (a *app) bindNight(p *prepared) error {
	a.night = p.Night
	a.nightNotices = nil
	a.nightOrder = ""
	a.nightTracked = false
	if a.night == nil {
		return nil
	}
	l := a.nightLedger
	if l == nil {
		return fmt.Errorf("553の共有台帳を開いていません")
	}
	l.start, l.open, l.session = p.Plan.Start, a.night.open, p.Plan.ID
	ref, _ := a.cfg.Selected()
	return l.change(func(s *nightAccount) error {
		m := a.markets[ref]
		if uses553(m) && s.owns(m) && s.Policy.Pending != nil && m.Portfolio.Orders[s.EntryID] != nil {
			a.nightOrder = s.EntryID
		}
		a.nightTracked = uses553(m) && s.observes(m)
		return nil
	})
}

// nightSecond は同秒の両指数通知を照合し、実際の判断・発注枠を同時に予約する。
//
// 引数は秒 at（time.Time）、気配 quotes（[]night553.Quote）、米前取得別の元通知 all/prior と追加 extra（[]night553.Signal）、原行 id（int64）。
// 返り値は台帳と発注待ち列の照合結果（error）。
func (a *app) nightSecond(at time.Time, quotes []night553.Quote, all, prior, extra []night553.Signal, id int64) error {
	ref, _ := a.cfg.Selected()
	m := a.markets[ref]
	if !uses553(m) {
		return nil
	}
	if !a.nightTracked && len(all)+len(prior)+len(extra) == 0 {
		if ref != "TOPIX" || len(quotes) == 0 {
			return nil
		}
		track, err := a.nightLedger.observeWallIfNeeded(m)
		if err != nil || !track {
			return err
		}
	}
	now := time.Now()
	allow := !at.Before(a.activeAt.Truncate(time.Second)) && now.Sub(at) < 31*time.Second &&
		!a.stopping && a.entriesEnabled() && a.slotBlockReason(m, now) == "" && now.Before(entryDeadline(m)) &&
		a.sessionTransitionReason(m) == "" && m.Saved.Plan.ID == a.plan.ID && m.OwnershipProblem == "" &&
		!m.Manager.HasPending()
	if len(a.cfg.Windows) > 0 && at.Before(m.Saved.SlotActivatedAt.Truncate(time.Second)) {
		allow = false
	}
	var out []strategy.Signal
	if err := a.nightLedger.change(func(s *nightAccount) error {
		if s.observes(m) {
			for _, q := range quotes {
				if string(q.Product) != ref {
					continue
				}
				s.Policy.OnQuote(q)
			}
		}
		if s.owns(m) && s.Policy.Holding != nil {
			reason := s.Policy.OnClock(at)
			out = m.Portfolio.Close553(s.Policy.TriggeredAt, reason)
		}
		a.nightTracked = s.observes(m)
		if len(all)+len(prior)+len(extra) == 0 || !allow || s.Owner != "" || len(out) > 0 {
			return nil
		}
		base := all
		if !s.Policy.PostEligible() {
			base = prior
		}
		sig, ok := s.Policy.Select(at, base, extra)
		if !ok {
			return nil
		}
		if string(sig.Product) != ref {
			s.Policy.Pending = nil // 対応商品の運転だけが同じ通知を所有できる。
			return nil
		}
		order := m.Portfolio.Open553(sig)
		if order == nil {
			return fmt.Errorf("553の共有枠と商品枠が一致しません")
		}
		s.Owner, s.EntryID, s.OrderProduct = m.Saved.Namespace, order.ID, m.Portfolio.Config.Product
		a.nightOrder, a.nightTracked = order.ID, true
		out = []strategy.Signal{*order}
		return nil
	}); err != nil {
		return err
	}
	return a.enqueue(m, out, id, now)
}
