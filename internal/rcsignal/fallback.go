package rcsignal

import "math"

// fallbackState は当場で15分の勢いが既に判明したかを保持します。
type fallbackState struct{ published bool }

// tally は公表済み各条件の成立数を数えます。
//
// 引数: votes（可変個数のbool）は各技術の条件。
// 返り値: int は成立数。
func tally(votes ...bool) int {
	count := 0
	for _, yes := range votes {
		if yes {
			count++
		}
	}
	return count
}

// fallbackVotes は同一の買売側について旧Tまたは局所補完の得票・資格を返します。
//
// 引数: r（row）は当時特徴、local（bool）は長期未公表時の局所判定。
// 返り値: int は得票（必要列が未知なら−1）、bool はその側の注文資格。
func fallbackVotes(r row, local bool) (int, bool) {
	v := r.get
	required := []string{"m5_ema21_delta_to_side", "m5_di_difference_to_side", "m5_hist_delta_to_side",
		"m5_rsi_delta_to_side", "m5_body_ratio_to_side", "m5_close_position_to_side", "m1_volume_relative_prior3"}
	if !local {
		required = append(required, "m15_ema21_delta_to_side", "m30_ema21_delta_to_side",
			"m15_di_difference_to_side", "m30_di_difference_to_side", "m15_hist_delta_to_side", "m15_rsi_delta_to_side",
			"bb15_position_sigma_to_side", "bb15_forward_room_125_ratio_to_side", "q0_entry_minus_ema8_atr5_to_side", "m5_tr_atr_ratio")
	}
	for _, name := range required {
		if x := v(name); math.IsNaN(x) || math.IsInf(x, 0) {
			return -1, false
		}
	}
	// ----------------------------------------
	ema, di := v("m5_ema21_delta_to_side") > 0, v("m5_di_difference_to_side") > 0
	hist, rsi := v("m5_hist_delta_to_side") > 0, v("m5_rsi_delta_to_side") > 0
	body := v("m5_body_ratio_to_side") > 0 && v("m5_close_position_to_side") > .5
	volume, spread := v("m1_volume_relative_prior3"), v("q0_spread_points")
	center, chase := v("m5_rsi_center_to_side"), v("q0_entry_minus_ema8_atr5_to_side")
	gate := spread > 0 && spread <= 20 && math.Abs(v("q0_last_minus_m1_close_atr5_to_side")) <= 1 &&
		center <= 25 && math.Abs(v("m5_rsi_delta_to_side")) <= 12 && volume >= .5
	if local {
		score := tally(ema, di, hist, rsi, body, volume >= .5)
		return score, gate && score >= 4 && (ema || di) && (hist || rsi || body) &&
			center >= -5 && math.Abs(chase) <= 1 && v("m5_tr_atr_ratio") <= 2
	}
	trend := tally(ema, v("m15_ema21_delta_to_side") > 0, v("m30_ema21_delta_to_side") > 0) >= 2
	strength := tally(di, v("m15_di_difference_to_side") > 0, v("m30_di_difference_to_side") > 0) >= 2
	h15, r15 := v("m15_hist_delta_to_side"), v("m15_rsi_delta_to_side")
	score := tally(trend, strength, hist && h15 > 0, rsi && r15 >= 0, body, volume >= 1,
		math.Abs(v("bb15_position_sigma_to_side")) <= 1 && v("bb15_forward_room_125_ratio_to_side")*125/200 >= .5,
		math.Abs(chase) <= 1 && v("m5_tr_atr_ratio") <= 1.5)
	return score, gate && score >= 5 && (trend || strength) && (hist && h15 >= 0 || rsi && r15 >= 0 || body) && chase <= 1
}

// step は元の補完を優先し、長期の未公表が続いた場だけ局所票を調べます。
//
// 引数: v（sides）は正規化済み買・売特徴、at/start（float64）は判断・開始のUNIX秒。
// 返り値: int は買い1、売り−1、見送り0。高得点側が不適格でも反対側へは回しません。
func (f *fallbackState) step(v sides, at, start float64) int {
	for _, side := range v {
		x := side.get("m15_hist_delta_to_side")
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			f.published = true
		}
	}
	for _, local := range []bool{false, true} {
		if local && (f.published || at-start < 180*60) {
			break
		}
		b, buy := fallbackVotes(v[0], local)
		s, sell := fallbackVotes(v[1], local)
		if b < 0 || s < 0 {
			continue
		}
		if b > s && buy {
			return 1
		}
		if s > b && sell {
			return -1
		}
	}
	return 0
}
