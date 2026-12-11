package strategy

import (
	"encoding/json"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
)

// Open553 は両市場の共有枠で選ばれた通知を一枚の新規依頼にする。
//
// 引数は候補 candidate（night553.Signal）。返り値は依頼（*Signal）、予約不可なら nil。
func (p *Portfolio) Open553(candidate night553.Signal) *Signal {
	if p.Config.Parameters.Method != "NIGHT_553" || string(candidate.Product) != p.Config.Reference || p.Core.Position.Quantity != 0 {
		return nil
	}
	risk := 150.0
	if p.Config.Reference == "TOPIX" {
		risk = 15
	}
	o := Observation{Reference: p.Config.Reference, Time: float64(candidate.At.Unix()), Index: p.LastIndex}
	s := p.emit(&p.Core, o, "new", candidate.Side, 1, 0, risk, candidate.Center, 0)
	if s != nil {
		s.Reason = "553 " + candidate.Source
		s.ValidUntil = float64(candidate.At.Add(31 * time.Second).Unix())
		s.Evidence, _ = json.Marshal(candidate)
		p.Orders[s.ID].Signal = *s
	}
	return s
}

// Close553 は未成立の保護・損切りを取り消さず、一枚の実保有を返済する。
//
// 引数は時刻 at（time.Time）と発動理由 reason（string）。返り値は返済依頼（[]Signal）。
func (p *Portfolio) Close553(at time.Time, reason string) []Signal {
	if reason == "" || p.Core.Position.Quantity == 0 {
		return nil
	}
	orders := p.FlattenOwner("core", float64(at.Unix()), "553 "+reason)
	for i := range orders {
		orders[i].ReasonCode = 553
		p.Orders[orders[i].ID].Signal = orders[i]
	}
	return orders
}
