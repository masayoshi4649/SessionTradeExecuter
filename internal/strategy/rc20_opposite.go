package strategy

import "math"

// rc20OppositePair は取得後の直近2主通知がともに短時間内の反対方向かを調べます。
//
// 引数: at(float64) は判断行の時刻です。
// 返り値: bool は直近が90秒以内、その前が180秒以内の反対通知の場合に真です。
func (p *Portfolio) rc20OppositePair(at float64) bool {
	older, latest := p.RC20.Notices[0], p.RC20.Notices[1]
	pos := &p.Core.Position
	return older.Side == -pos.Side && latest.Side == -pos.Side &&
		older.Index > pos.EntryIndex && older.Time >= pos.EntryTime &&
		at-older.Time <= 180 && at-latest.Time <= 90
}

// observeRC20Opposite は保有中の反対主通知を記録し、その後の正常板で所有する1枚の返済を要求します。
//
// 引数: o(Observation) は最新の観測、actionable(bool) は新鮮で正常な発注可能板かを表します。
// 返り値: []Signal は先行する出口のない場合の早期返済要求です。反転新規は実返済約定後に予約します。
func (p *Portfolio) observeRC20Opposite(o Observation, actionable bool) []Signal {
	r, pos, d := p.RC20, &p.Core.Position, o.RC20
	if r.CloseReason != 0 || r.Forced != "" || r.TemporaryClose != "" {
		r.Opposite = nil
		return nil
	}
	if q := r.Opposite; q != nil {
		if d.CancelPending {
			q.ValidUntil = math.Min(q.ValidUntil, o.Time)
		}
		if actionable && o.Index > q.Index && o.Time >= q.At+1 {
			return p.emitRC20(o, "close", -pos.Side, pos.Risk, rcOpposite)
		}
		return nil
	}

	// ----------------------------------------
	if !actionable || d.MainSide != -pos.Side || d.CancelPending || p.Core.Pending != "" ||
		o.Index <= pos.EntryIndex || o.Time < pos.EntryTime || o.Time >= p.Session.End-960 ||
		(d.ValidUntil > 0 && o.Time >= d.ValidUntil) {
		return nil
	}
	move := float64(pos.Side) * (liquidation(o, pos.Side) - pos.Average)
	if p.Rules.Bool("rc20.opposite_exit", map[string]any{"move": move, "signal_width": d.MainWidth, "opposite_pair": p.rc20OppositePair(o.Time)}) {
		deadline := math.Min(o.Time+30, p.Session.End-960)
		if d.ValidUntil > 0 {
			deadline = math.Min(deadline, d.ValidUntil)
		}
		r.Opposite = &rcReservation{Side: d.MainSide, Reason: rcOpposite, At: o.Time, Width: d.MainWidth, Index: o.Index, ValidUntil: deadline}
	}
	return nil
}
