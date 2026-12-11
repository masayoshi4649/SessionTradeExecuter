package strategy

import (
	"math"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// rc20Minute は日経ラージの有効な最終約定値から価格時計で作った1分間の四本値です。
type rc20Minute struct {
	Minute                 int64
	Open, High, Low, Close float64
}

// rc20Reentry は前3分と現在分、直近の固定損切りの実約定時計、および未再取得の売買側を保持します。
type rc20Reentry struct {
	Bars                     [4]rc20Minute
	StopSide                 int
	PreviousStop, LatestStop float64
}

// observe は最新の約定値を価格時計の分に加えます。価格が無効な行や空白の分を補間しません。
//
// 引数: at, last(float64) は観測の価格時刻とラージの最終約定値です。
// 返り値: なし。現在分を含め、直近に値のあった4分を状態に残します。
func (r *rc20Reentry) observe(at, last float64) {
	if last <= 0 || !finite(last) {
		return
	}
	minute := int64(at) / 60
	bar := &r.Bars[3]
	if bar.Minute != minute || bar.Open == 0 {
		copy(r.Bars[:3], r.Bars[1:])
		*bar = rc20Minute{Minute: minute, Open: last, High: last, Low: last, Close: last}
		return
	}
	bar.High = math.Max(bar.High, last)
	bar.Low = math.Min(bar.Low, last)
	bar.Close = last
}

// recordClose は実際に返済できた1枚をもとに、直近2件の連続した固定損切りを更新します。
//
// 引数: reason, side(int) は返済理由と元玉の側、at(float64) は返済の約定時刻です。
// 返り値: なし。固定損切り以外の返済は連続列をリセットします。
func (r *rc20Reentry) recordClose(reason, side int, at float64) {
	if reason != rcStop {
		r.PreviousStop, r.LatestStop, r.StopSide = 0, 0, 0
		return
	}
	r.PreviousStop, r.LatestStop, r.StopSide = r.LatestStop, at, side
}

// skip は新しい主入口又は初参加補完が成立した原行だけで再取得の可否を調べます。
//
// 引数: q(*rcReservation) は新規予約候補、policy(*rules.Runtime) は本手法の条件です。
// 返り値: bool はこの通知を見送る場合に真です。許可後の約定待機中には再評価しません。
func (r *rc20Reentry) skip(q *rcReservation, policy *rules.Runtime) bool {
	if r.PreviousStop > 0 && r.LatestStop-r.PreviousStop <= policy.Number("rc20.reentry_stop_window_sec", nil) &&
		q.At < r.LatestStop+policy.Number("rc20.reentry_pause_sec", nil) {
		return true
	}
	if r.StopSide != q.Side || q.Reason != rcMain || q.Width != 150 || !policy.Bool("rc20.reentry_mp_guard", nil) {
		return false
	}

	// ----------------------------------------
	minute := int64(q.At) / 60
	start := 1
	if r.Bars[3].Minute == minute {
		start = 0
	}
	bars := r.Bars[start : start+3]
	first := minute - 3
	for i, bar := range bars {
		if bar.Open == 0 || bar.Minute != first+int64(i) {
			return true
		}
	}
	bar := bars[2]
	high := math.Max(bar.High, math.Max(bars[0].High, bars[1].High))
	low := math.Min(bar.Low, math.Min(bars[0].Low, bars[1].Low))
	side := float64(q.Side)
	return side*(bar.Close-bar.Open) < 0 && side*(2*bar.Close-high-low) < 0
}

// valid は保存された実決済時計と分足が、復元可能な組み合わせであることを確かめます。
//
// 引数: lastExit(float64) は最後の実返済時刻、qty(int) は現保有枚数です。
// 返り値: bool は時刻順・四本値・損切り記録が整合する場合に真です。
func (r *rc20Reentry) valid(lastExit float64, qty int) bool {
	if !finite(r.PreviousStop) || !finite(r.LatestStop) || r.PreviousStop < 0 || r.LatestStop < r.PreviousStop ||
		(r.LatestStop != 0 && r.LatestStop != lastExit) || r.StopSide < -1 || r.StopSide > 1 ||
		(r.StopSide != 0 && (qty != 0 || r.LatestStop == 0)) {
		return false
	}
	var previous int64
	for _, bar := range r.Bars {
		if bar == (rc20Minute{}) && previous == 0 {
			continue
		}
		if bar.Minute <= previous || bar.Low <= 0 || !finite(bar.High) || !finite(bar.Low) ||
			!finite(bar.Open) || !finite(bar.Close) || bar.Open < bar.Low || bar.Open > bar.High ||
			bar.Close < bar.Low || bar.Close > bar.High {
			return false
		}
		previous = bar.Minute
	}
	return true
}
