package strategy

import (
	"errors"
	"math"
	"time"
)

const (
	rcPointTrail = "RC20 値幅追尾"
	rcCashTrail  = "RC20 円額追尾"
	rcCashWindow = "RC20 終盤50%保護"
)

// rcTrailPolicy は選択した手法の尺度で往復費用・保護設定と当日の窓を保持します。
type rcTrailPolicy struct {
	inPoints                  bool
	cost, arm, giveback       float64
	windowArm, windowFraction float64
	windowStart, windowEnd    float64
}

// bindRC20Trail は選択した尺度の定数を一度だけ読み、当日14時30分からの窓を確定します。
//
// 引数: inPoints(bool) は指数の値幅で判定する場合に真です。
// 返り値: error は費用・閾値・割合の不整合又は外部式の評価失敗です。
func (p *Portfolio) bindRC20Trail(inPoints bool) error {
	day := time.Unix(int64(p.Session.Start), 0).In(time.FixedZone("日本標準時", 9*3600))
	start := time.Date(day.Year(), day.Month(), day.Day(), 14, 30, 0, 0, day.Location())
	cost, arm, giveback, windowArm := "rc20.cash_cost_yen", "rc20.cash_arm_yen", "rc20.cash_giveback_yen", "rc20.window_arm_yen"
	if inPoints {
		cost, arm, giveback, windowArm = "rc20.cost_pt", "rc20.trail_arm_pt", "rc20.giveback_pt", "rc20.window_arm_pt"
	}
	policy := &rcTrailPolicy{
		inPoints:       inPoints,
		cost:           p.Rules.Number(cost, nil),
		arm:            p.Rules.Number(arm, nil),
		giveback:       p.Rules.Number(giveback, nil),
		windowArm:      p.Rules.Number(windowArm, nil),
		windowFraction: p.Rules.Number("rc20.window_fraction", nil),
		windowStart:    float64(start.Unix()), windowEnd: float64(start.Add(30 * time.Minute).Unix()),
	}
	if err := p.Rules.Err(); err != nil {
		return err
	}
	if policy.cost < 0 || policy.arm <= policy.giveback || policy.giveback <= 0 ||
		policy.windowArm <= 0 || policy.windowFraction <= 0 || policy.windowFraction > 1 {
		return errors.New("RC20の往復費用、追尾の起動・反落の閾値又は終盤の保護割合が不正です")
	}
	p.rcTrail = policy
	return nil
}

// markRC20Trail は清算側の順行幅と観測済みの最大幅から追加の返済条件を調べます。
//
// 引数: at, move, previousPeak(float64) は原行の時刻、現在の粗順行pt、直前までの最高順行ptです。
// 返り値: なし。対象建玉に接触時の条件と、返済要求が可能になる時刻を保存します。
func (p *Portfolio) markRC20Trail(at, move, previousPeak float64) {
	r, policy := p.RC20, p.rcTrail
	var reason string
	var floor float64
	if policy.inPoints {
		reason, floor = policy.contact(at, move, previousPeak, &r.WindowPeakPoints, rcPointTrail)
		if reason != "" {
			r.PointsTrigger, r.ProtectionFloorPoints = reason, floor
		}
	} else {
		multiplier := p.Config.PointValue
		reason, floor = policy.contact(at, move*multiplier, previousPeak*multiplier, &r.WindowPeakYen, rcCashTrail)
		if reason != "" {
			r.CashTrigger, r.CashFloorYen = reason, floor
		}
	}
	if reason != "" {
		r.CloseReason, r.CloseAfter = rcProtection, at+1
	}
}

// contact は終日の最高値からの反落または終盤の窓での最高値に対する割合を判定します。
//
// 引数: at(float64) は原行時刻、gross・highest(float64) は手法の尺度での粗評価と直前の最高評価、
// windowPeak(*float64) は同じ尺度の窓内最高費用後評価、trail(string) は終日追尾の返済理由です。
// 返り値: string は成立した理由、float64 はその費用後の床です。未成立なら空文字と0です。
func (policy *rcTrailPolicy) contact(at, gross, highest float64, windowPeak *float64, trail string) (string, float64) {
	net, peak := gross-policy.cost, highest-policy.cost
	hit := net <= peak-policy.giveback
	if policy.inPoints {
		// 費用幅は同じ玉の両端で相殺される。整数ptの反落境界に小数費用の丸めを持ち込まない。
		hit = gross <= highest-policy.giveback
	}
	if peak >= policy.arm && hit {
		return trail, peak - policy.giveback
	}
	if at < policy.windowStart || at >= policy.windowEnd {
		return "", 0
	}

	// ----------------------------------------
	previous := *windowPeak
	*windowPeak = math.Max(previous, net)
	floor := previous * policy.windowFraction
	if previous >= policy.windowArm && net <= floor {
		return rcCashWindow, floor
	}
	return "", 0
}
