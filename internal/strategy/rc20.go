package strategy

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rcsignal"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// RC20Decision は一つの原板行までに公表された199_02の入口候補です。
type RC20Decision = rcsignal.Signal

const (
	rcMain = 201 + iota
	rcFallback
	rcTake
	rcStop
	rcProtection
	rcSession
	rcOpposite
	rcReverse
)

// rcReservation は新規要求から1秒後の最初の正常気配を待つ買売共通の一枠です。
type rcReservation struct {
	Side, Reason int
	At, Width    float64
	ValidUntil   float64
	Index        int64
}

// rcBarrier は追尾で手仕舞った後も観測する、元の建値とIFDの片幅です。
type rcBarrier struct {
	Side         int
	Entry, Width float64
}

// rcNotice は有効な幅を持つ主入口の公表です。初参加補完は含まれません。
type rcNotice struct {
	Side  int
	Time  float64
	Index int64
}

// RC20Portfolio は取得待機、保護、所有建玉、初参加と再開条件をセッション単位で保存します。
// 実建玉・未決の証券注文は共通のCoreとOrdersへ記録します。
type RC20Portfolio struct {
	Reentry               *rc20Reentry   `json:",omitempty"`
	Reservation           *rcReservation `json:",omitempty"`
	Opposite              *rcReservation `json:",omitempty"`
	Barrier               *rcBarrier     `json:",omitempty"`
	Notices               [2]rcNotice
	HoldID                string
	Forced                string
	LateClose             map[string]string `json:",omitempty"`
	TemporaryClose        string            `json:",omitempty"`
	LastExit              float64
	BlockedAt             float64
	Armed                 bool
	Narrow                bool
	NarrowPeak            float64
	CloseReason           int
	CloseAfter            float64
	WindowPeakYen         float64 `json:",omitempty"`
	CashTrigger           string  `json:",omitempty"`
	CashFloorYen          float64 `json:",omitempty"`
	WindowPeakPoints      float64 `json:",omitempty"`
	ProtectionFloorPoints float64 `json:",omitempty"`
	PointsTrigger         string  `json:",omitempty"`
}

// rc20PriceExit は取引時に有効な固定利確・損切条件を同じ清算側気配で判定します。
//
// 引数: move, width(float64) は建値から見た順行と当初の片幅です。
// 返り値: int は固定利確・固定損切の理由コード、未到達なら0です。
func (p *Portfolio) rc20PriceExit(move, width float64) int {
	env := map[string]any{"move": move, "width": width}
	if p.Rules.Bool("rc20.target", env) {
		return rcTake
	}
	if p.Rules.Bool("rc20.stop", env) {
		return rcStop
	}
	return 0
}

// rc20Mark は実建玉の清算側で固定注文と二種類の追尾を価格順に更新します。
//
// 引数: o(Observation) は取得より後の正常なラージ板です。
// 返り値: なし。固定注文は到達原行、追尾は発動から1秒以降に返済可能にします。
func (p *Portfolio) rc20Mark(o Observation) {
	r, pos := p.RC20, &p.Core.Position
	move := float64(pos.Side) * (liquidation(o, pos.Side) - pos.Average)
	fixed := p.rc20PriceExit(move, pos.Risk)
	if fixed != 0 {
		// 発動から最短1秒を待つ間も、元の価格注文が先着できます。
		if r.CloseReason == 0 || r.CloseReason == rcProtection {
			r.CloseReason, r.CloseAfter = fixed, o.Time
		}
		return
	}
	if r.CloseReason != 0 {
		return
	}
	// ----------------------------------------
	previousPeak := pos.Peak
	pos.Peak = math.Max(pos.Peak, move)
	wasArmed := r.Armed
	env := map[string]any{"peak": pos.Peak, "width": pos.Risk}
	if p.Rules.Bool("rc20.broad_arm", env) {
		pos.Floor = math.Max(pos.Floor, p.Rules.Number("rc20.broad_floor", env))
		r.Armed = true
	}
	pair := p.rc20OppositePair(o.Time)
	if !r.Narrow && p.Rules.Bool("rc20.narrow_arm", map[string]any{
		"peak": pos.Peak, "move": move, "width": pos.Risk, "opposite_pair": pair,
	}) {
		r.Narrow, r.NarrowPeak = true, move
	}
	if r.Narrow {
		r.NarrowPeak = math.Max(r.NarrowPeak, move)
		floor := p.Rules.Number("rc20.narrow_floor", map[string]any{"peak": r.NarrowPeak, "width": pos.Risk})
		pos.Floor = math.Max(pos.Floor, floor)
		r.Armed = true
	}
	if wasArmed && move <= pos.Floor {
		r.CloseReason, r.CloseAfter = rcProtection, o.Time+1
	} else if p.rcTrail != nil {
		p.markRC20Trail(o.Time, move, previousPeak)
	}
}

// observeRC20 は公表・取得・返済・元価格到達の各時計を一つの口座で進めます。
//
// 引数: o(Observation) は原行、allow, emit, fresh(bool) は新規許可、実発注経路、鮮度です。
// 返り値: []Signal は当時出せる依頼、error は入力または設定の不整合です。
func (p *Portfolio) observeRC20(o Observation, allow, emit, fresh bool) ([]Signal, error) {
	r, pos, d := p.RC20, &p.Core.Position, o.RC20
	cutoff := p.Session.End - 960
	if (d.MainSide != 0 && (absRC20Side(d.MainSide) != 1 || !(d.MainWidth > 0) || !finite(d.MainWidth))) ||
		(d.FallbackSide != 0 && (absRC20Side(d.FallbackSide) != 1 || !(d.FallbackWidth > 0) || !finite(d.FallbackWidth))) {
		return nil, errors.New("RC20の入口の方向又は片幅が不正です")
	}
	if r.Reentry != nil && o.Time >= p.Session.Start && o.Time < p.Session.End {
		r.Reentry.observe(o.Time, o.Last)
	}
	if o.Time >= p.Session.Start && o.Time < cutoff && d.MainSide != 0 {
		r.Notices = [2]rcNotice{r.Notices[1], {Side: d.MainSide, Index: o.Index, Time: o.Time}}
	}
	normal := quoteValid(o)
	if b := r.Barrier; b != nil && normal {
		move := float64(b.Side) * (liquidation(o, b.Side) - b.Entry)
		if p.rc20PriceExit(move, b.Width) != 0 {
			r.Barrier, r.BlockedAt = nil, o.Time
		}
	}
	// ----------------------------------------
	if pos.Quantity > 0 {
		if normal && o.Index > pos.EntryIndex && o.Time >= pos.EntryTime {
			p.rc20Mark(o)
		}
		if r.Forced == "" && o.Time >= cutoff+1 && (r.CloseReason == 0 || r.CloseReason == rcProtection) {
			r.CloseReason, r.CloseAfter = rcSession, o.Time
		}
		if err := p.Rules.Err(); err != nil {
			return nil, err
		}
		if emit && fresh && normal && r.CloseReason != 0 && o.Time >= r.CloseAfter {
			return p.emitRC20(o, "close", -pos.Side, pos.Risk, r.CloseReason), nil
		}
		if p.Config.Parameters.Method == rules.RC20OppositeMethod {
			return p.observeRC20Opposite(o, emit && fresh && normal), p.Rules.Err()
		}
		return nil, nil
	}
	if err := p.Rules.Err(); err != nil {
		return nil, err
	}
	// ----------------------------------------
	if !allow || !emit || !fresh || o.Time < p.Session.Start+1200 || o.Time >= cutoff || r.Forced != "" {
		r.Reservation = nil
		return nil, nil
	}
	if q := r.Reservation; q != nil && q.Reason == rcReverse && d.CancelPending {
		r.Reservation = nil
	}
	if p.Core.Pending != "" || r.Barrier != nil || o.Time <= r.LastExit || o.Time <= r.BlockedAt {
		return nil, nil
	}
	if q := r.Reservation; q != nil {
		if o.Time >= q.At+30 || (q.ValidUntil > 0 && o.Time >= q.ValidUntil) || d.CancelPending {
			r.Reservation = nil
		} else if normal && o.Index > q.Index && o.Time >= q.At+1 {
			out := p.emitRC20(o, "new", q.Side, q.Width, q.Reason)
			r.Reservation = nil
			return out, nil
		} else {
			return nil, nil
		}
	}
	// 研究の初回補完は開始45分以降かつ、主を含めて一度も取得していない時だけです。
	if d.ValidUntil > 0 && o.Time >= d.ValidUntil {
		return nil, nil
	}
	if d.MainSide != 0 {
		r.Reservation = &rcReservation{Side: d.MainSide, Width: d.MainWidth, At: o.Time, Index: o.Index, Reason: rcMain, ValidUntil: d.ValidUntil}
	} else if d.FallbackSide != 0 && !p.CoreEntered && o.Time >= p.Session.Start+2700 {
		r.Reservation = &rcReservation{Side: d.FallbackSide, Width: d.FallbackWidth, At: o.Time, Index: o.Index, Reason: rcFallback, ValidUntil: d.ValidUntil}
	}
	if r.Reentry != nil && r.Reservation != nil && r.Reentry.skip(r.Reservation, p.Rules) {
		r.Reservation = nil
	}
	return nil, nil
}

// absRC20Side は設定から来る方向の絶対値を返します。
//
// 引数: side(int) は方向。返り値: int は絶対値です。
func absRC20Side(side int) int {
	if side < 0 {
		return -side
	}
	return side
}

// emitRC20 は取得・返済の理由と実建玉IDを、同一の注文台帳に確定します。
//
// 引数: o(Observation)、action(string)、side(int)、width(float64)、reason(int) は板と注文条件です。
// 返り値: []Signal は予約に成功した1枚の依頼、予約中ならnilです。
func (p *Portfolio) emitRC20(o Observation, action string, side int, width float64, reason int) []Signal {
	s := p.emit(&p.Core, o, action, side, 1, reason, width, 0, 0)
	if s == nil {
		return nil
	}
	names := map[int]string{rcMain: "199_02 主入口", rcFallback: "199_02 初参加補完",
		rcTake: "RC20 固定利確", rcStop: "RC20 固定損切", rcProtection: "RC20 利益保護", rcSession: "RC20 場末返済",
		rcOpposite: "RC20 反対主通知で返済", rcReverse: "RC20 反対主通知でドテン"}
	s.Reason = names[reason]
	var cashFloor, protectionFloorPoints float64
	if reason == rcProtection && p.rcTrail != nil {
		if p.RC20.CashTrigger != "" {
			s.Reason, cashFloor = p.RC20.CashTrigger, p.RC20.CashFloorYen
		}
		if p.RC20.PointsTrigger != "" {
			s.Reason, protectionFloorPoints = p.RC20.PointsTrigger, p.RC20.ProtectionFloorPoints
		}
		if s.Reason == rcCashWindow && p.rcTrail.windowFraction != 0.5 {
			s.Reason = "RC20 終盤割合保護"
		}
	}
	if q := p.RC20.Reservation; action == "new" && q != nil {
		s.ValidUntil = math.Min(q.At+30, p.Session.End-960)
		if q.ValidUntil > 0 {
			s.ValidUntil = math.Min(s.ValidUntil, q.ValidUntil)
		}
	}
	evidence := struct {
		Reservation           *rcReservation  `json:"reservation,omitempty"`
		Opposite              *rcReservation  `json:"opposite,omitempty"`
		Market                json.RawMessage `json:"market"`
		Notices               [2]rcNotice     `json:"last_main_signals"`
		Floor                 float64         `json:"floor_points"`
		CashFloor             float64         `json:"cash_floor_yen,omitempty"`
		ProtectionFloorPoints float64         `json:"protection_floor_points,omitempty"`
	}{p.RC20.Reservation, p.RC20.Opposite, s.Evidence, p.RC20.Notices, p.Core.Position.Floor, cashFloor, protectionFloorPoints}
	s.Evidence, _ = json.Marshal(evidence)
	if action == "close" {
		s.Targets = []LotTarget{{ID: p.RC20.HoldID, Quantity: 1}}
		if p.RC20.Forced != "" {
			s.Reason = p.RC20.Forced
		} else if p.RC20.TemporaryClose != "" {
			s.Reason = p.RC20.TemporaryClose
		}
		if reason == rcProtection && p.RC20.Barrier == nil {
			p.RC20.Barrier = &rcBarrier{Side: p.Core.Position.Side, Entry: p.Core.Position.Average, Width: width}
		}
	}
	p.Orders[s.ID].Signal = *s
	return []Signal{*s}
}

// fillRC20 は証券会社で確認した実新規・実返済だけを一枚口座に反映します。
//
// 引数: f(Fill) は冪等性検査済み約定、order(*orderState) はその予約。
// 返り値: error は他建玉との混同、取消後の矛盾、枚数不整合です。
func (p *Portfolio) fillRC20(f Fill, order *orderState) error {
	r, pos, s := p.RC20, &p.Core.Position, order.Signal
	if s.Owner != "core" || f.Quantity != 1 || order.Filled != 0 {
		return errors.New("RC20の所有又は一枚枠が不一致です")
	}
	if s.Action == "new" {
		if pos.Quantity != 0 || r.HoldID != "" || f.HoldID == "" || len(f.Closed) != 0 {
			return errors.New("RC20新規の実建玉ID又は残量が不一致です")
		}
		*pos = Position{Owner: "core", Side: s.Side, Quantity: 1, InitialQuantity: 1, Average: f.Price,
			EntryTime: f.Time, EntryIndex: p.LastIndex, Risk: s.Risk, Floor: -s.Risk,
			Fees: pos.Fees, Realized: pos.Realized, RiskFraction: 1}
		r.HoldID, r.Reservation = f.HoldID, nil
		if r.Reentry != nil {
			r.Reentry.StopSide = 0
		}
		p.CoreEntered = true
		if reason := r.LateClose[s.ID]; reason != "" {
			r.TemporaryClose = reason
			delete(r.LateClose, s.ID)
		}
		if r.Forced != "" || r.TemporaryClose != "" || f.Time >= p.Session.End-960 {
			r.CloseReason, r.CloseAfter = rcSession, f.Time
		}
	} else {
		if pos.Quantity != 1 || pos.Side != -s.Side || len(s.Targets) != 1 || s.Targets[0] != (LotTarget{r.HoldID, 1}) ||
			len(f.Closed) != 1 || f.Closed[0] != s.Targets[0] {
			return errors.New("RC20返済の対象建玉、方向又は枚数が不一致です")
		}
		pos.Realized += float64(pos.Side) * (f.Price - pos.Average) * p.Config.PointValue
		if r.Reentry != nil {
			r.Reentry.recordClose(s.ReasonCode, pos.Side, f.Time)
		}
		if s.ReasonCode != rcProtection {
			r.Barrier = nil
		}
		if s.ReasonCode == rcOpposite && p.Rules.Bool("rc20.opposite_wait", nil) {
			r.Barrier = &rcBarrier{Side: pos.Side, Entry: pos.Average, Width: pos.Risk}
		}
		if q := r.Opposite; q != nil && s.ReasonCode == rcOpposite && r.CloseReason == 0 &&
			r.Forced == "" && r.TemporaryClose == "" && f.Time < q.ValidUntil && p.Rules.Bool("rc20.opposite_reverse", nil) {
			r.Reservation = &rcReservation{Side: q.Side, Width: q.Width, Reason: rcReverse, At: f.Time, Index: p.LastIndex, ValidUntil: q.ValidUntil}
		}
		r.Opposite = nil
		pos.Side, pos.Quantity = 0, 0
		r.HoldID, r.LastExit, r.Armed, r.Narrow, r.NarrowPeak = "", f.Time, false, false, 0
		r.TemporaryClose = ""
		r.CloseReason, r.CloseAfter = 0, 0
		r.WindowPeakYen, r.CashFloorYen, r.CashTrigger = 0, 0, ""
		r.WindowPeakPoints, r.ProtectionFloorPoints, r.PointsTrigger = 0, 0, ""
	}
	pos.Fees += f.Fee
	order.Filled++
	p.Executions[f.ExecutionID] = f
	return nil
}

// doneRC20 は照合済みの注文終了後に予約を解放し、拒否された返済希望を残します。
//
// 引数: order(*orderState) は終了した注文。返り値: error は正常時nilです。
func (p *Portfolio) doneRC20(order *orderState) error {
	if p.Core.Pending == order.Signal.ID {
		p.Core.Pending = ""
	}
	return nil
}

// flattenRC20 は時限・手動停止で新規待機を解除し、所有済み玉だけに返済を要求します。
//
// 引数: owner(string) は担当、空は全担当、at(float64) は要求時刻、reason(string) は理由です。
// 返り値: []Signal は発行した返済依頼、未取得又は別担当ならnilです。
func (p *Portfolio) flattenRC20(owner string, at float64, reason string) []Signal {
	if owner != "" && owner != "core" {
		return nil
	}
	r := p.RC20
	r.Reservation, r.Opposite, r.Forced = nil, nil, reason
	if r.Forced == "" {
		r.Forced = "RC20 全返済"
	}
	r.CloseReason, r.CloseAfter = rcSession, at
	pos := &p.Core.Position
	if pos.Quantity == 0 {
		return nil
	}
	o := Observation{Reference: p.Config.Reference, Index: p.LastIndex, Time: at}
	return p.emitRC20(o, "close", -pos.Side, pos.Risk, rcSession)
}

// FlattenTemporary は受信中断による返済と、復旧後まで残すべき新規禁止を区別します。
//
// 引数: at(float64) は検知時刻、reason(string) は中断理由です。
// 返り値: []Signal は所有済み実玉の返済依頼。他手法は元の返済経路を使います。
func (p *Portfolio) FlattenTemporary(at float64, reason string) []Signal {
	if p.RC20 == nil {
		return p.Flatten(at, reason)
	}
	r := p.RC20
	r.Reservation, r.Opposite = nil, nil
	if order := p.Orders[p.Core.Pending]; order != nil && !order.Done && order.Signal.Action == "new" && order.Filled == 0 {
		if r.LateClose == nil {
			r.LateClose = map[string]string{}
		}
		r.LateClose[order.Signal.ID] = reason
	}
	pos := p.Core.Position
	if pos.Quantity == 0 {
		return nil
	}
	r.TemporaryClose, r.CloseReason, r.CloseAfter = reason, rcSession, at
	o := Observation{Reference: p.Config.Reference, Index: p.LastIndex, Time: at}
	return p.emitRC20(o, "close", -pos.Side, pos.Risk, rcSession)
}

// restoreRC20 は取得待ち・実建玉・返済対象の取り合わせを再起動前に検査します。
//
// 引数: なし。返り値: error は不正な口座・予約・台帳との不一致です。
func (p *Portfolio) restoreRC20() error {
	r, pos := p.RC20, p.Core.Position
	if r == nil || pos.Quantity < 0 || pos.Quantity > 1 || (pos.Quantity == 1) != (r.HoldID != "") || p.Extra.Position.Quantity != 0 {
		return errors.New("RC20の保存口座と一枚枠が不一致です")
	}
	if (r.Reentry != nil) != (p.Config.Parameters.Method == rules.RC20ReentryMethod) ||
		(r.Reentry != nil && !r.Reentry.valid(r.LastExit, pos.Quantity)) {
		return errors.New("RC20の保存された損切り後の時計、方向又は分足が不正です")
	}
	if pos.Quantity == 1 && (absRC20Side(pos.Side) != 1 || pos.Risk <= 0 || pos.Average <= 0 || !p.CoreEntered) {
		return errors.New("RC20の保存建玉の売買側・幅・建値が不正です")
	}
	if !validRC20TrailState(r.WindowPeakYen, r.CashFloorYen, r.CashTrigger, rcCashTrail,
		p.rcTrail != nil && !p.rcTrail.inPoints && pos.Quantity == 1) ||
		!validRC20TrailState(r.WindowPeakPoints, r.ProtectionFloorPoints, r.PointsTrigger, rcPointTrail,
			p.rcTrail != nil && p.rcTrail.inPoints && pos.Quantity == 1) {
		return errors.New("RC20の保存された終盤最高値、保護床又はその単位が不正です")
	}
	pending := p.Orders[p.Core.Pending]
	if q := r.Reservation; q != nil && (absRC20Side(q.Side) != 1 || q.Width <= 0 ||
		(q.Reason != rcMain && q.Reason != rcFallback && q.Reason != rcReverse) || pos.Quantity != 0 || r.Barrier != nil ||
		(q.Reason == rcReverse && (p.Config.Parameters.Method != rules.RC20OppositeMethod || q.ValidUntil <= q.At)) ||
		(p.Core.Pending != "" && !(q.Reason == rcReverse && pending != nil && pending.Filled == 1 && pending.Signal.ReasonCode == rcOpposite))) {
		return errors.New("RC20の保存新規予約が不整合です")
	}
	if q := r.Opposite; q != nil && (p.Config.Parameters.Method != rules.RC20OppositeMethod || pos.Quantity != 1 ||
		q.Side != -pos.Side || q.Reason != rcOpposite || !finite(q.Width) || q.Width <= 0 || q.Index <= pos.EntryIndex ||
		!finite(q.At) || !finite(q.ValidUntil) || q.At < pos.EntryTime || q.ValidUntil > q.At+30) {
		return errors.New("RC20の反対主通知と所有建玉が不一致です")
	}
	if b := r.Barrier; b != nil && (absRC20Side(b.Side) != 1 || b.Width <= 0 || b.Entry <= 0) {
		return errors.New("RC20の再開待機価格が不正です")
	}
	if p.Core.Pending != "" {
		order := p.Orders[p.Core.Pending]
		if order == nil || order.Done || order.Signal.ID != p.Core.Pending || order.Signal.Quantity != 1 ||
			order.Signal.Owner != "core" || (order.Signal.Action != "new" && order.Signal.Action != "close") {
			return errors.New("RC20の未決注文と保存台帳が一致しません")
		}
	}
	for id, order := range p.Orders {
		if order == nil || (!order.Done && id != p.Core.Pending) {
			return errors.New("RC20の台帳に対応しない未決注文があります")
		}
	}
	return nil
}

// validRC20TrailState は保存された保護状態の単位、金額又は値幅、発動理由を検査します。
//
// 引数: windowPeak・floor(float64) は窓内最高値と接触した床、reason・trail(string) は発動理由と認める終日理由、
// enabled(bool) はこの単位の手法が実際に保有中かを示します。
// 返り値: bool は状態をこの建玉に復元できる場合に真です。
func validRC20TrailState(windowPeak, floor float64, reason, trail string, enabled bool) bool {
	if !enabled {
		return windowPeak == 0 && floor == 0 && reason == ""
	}
	return finite(windowPeak) && finite(floor) && windowPeak >= 0 && floor >= 0 &&
		(reason == "" || reason == trail || reason == rcCashWindow) && (reason == "") == (floor == 0)
}
