// Package rcsignal は確定した1・5分足とラージの板を日経199_02の判断へ変換します。
package rcsignal

import (
	"fmt"
	"math"

	bg "github.com/masayoshi4649/SessionTradeExecuter/internal/rcsignal/background"
	fx "github.com/masayoshi4649/SessionTradeExecuter/internal/rcsignal/features"
)

type OHLC = bg.OHLC
type Value = bg.Value
type chartBar struct {
	OHLC       OHLC
	PriceKnown bool
}

// BarのTimeは開始時刻。確定した足だけを渡し、未観測の価格は0、量はVolumeKnownで表します。
type Bar struct {
	Time, Open, High, Low, Close, Volume, Received float64
	VolumeKnown                                    bool
}
type Quote struct{ Time, Received, Last, Bid, Ask float64 }
type Signal struct {
	MainSide, FallbackSide   int
	MainWidth, FallbackWidth float64
	ValidUntil               float64
	CancelPending            bool
}
type Engine struct {
	session, contract                                      string
	start, end, lastTime, nextMinute, nextFive, historyEnd float64
	sequence                                               int
	one, five                                              map[float64]Bar
	technical                                              [3]numeric
	dmi                                                    [3]dmiState
	bank                                                   *bg.Bank
	started                                                bool
	minutes                                                []fx.Minute
	policy                                                 policy
	fault                                                  error
}

var columns = fx.Catalog()
var widths = [3]int{300, 900, 1800}

// New は指定場の入力時計と指標器を初期化します。
//
// 引数: session/contract(string)は場・限月、start/end(float64)は場の両端Unix秒。
// 返り値: *Engine。限月の過去場は最初の板より先にPrimeで入力できます。
func New(session, contract string, start, end float64) *Engine {
	e := &Engine{session: session, contract: contract, start: start, end: end, nextMinute: start, nextFive: start + 300, one: map[float64]Bar{}, five: map[float64]Bar{}, bank: bg.NewBank()}
	if session == "" || contract == "" || !finite(start, end) || end <= start {
		e.fault = fmt.Errorf("199_02の場または限月が不正")
	}
	for i := range widths {
		e.technical[i] = freshNumeric()
	}
	return e
}

// Err は指標の契約違反によって停止した場合の原因を返します。
//
// 引数: なし。返り値: error は正常時nilです。
func (e *Engine) Err() error { return e.fault }

// Candles は実受信済みの確定足を格子に登録します。
//
// 引数: minutes(int)は1又は5、bars([]Bar)は確定OHLCVと受信時刻。返り値: なし。
func (e *Engine) Candles(minutes int, bars []Bar) {
	if e.fault != nil || (minutes != 1 && minutes != 5) {
		return
	}
	table := e.one
	if minutes == 5 {
		table = e.five
	}
	for _, b := range bars {
		if b.Time < e.start || b.Time+float64(60*minutes) > e.end || math.Mod(b.Time-e.start, float64(minutes*60)) != 0 {
			continue
		}
		// 同じ足の再取得で初回受信時計を遅らせない。
		if old, ok := table[b.Time]; ok {
			first := old.Received
			old.Received = b.Received
			if old != b {
				e.fault = fmt.Errorf("199_02の確定%d分足が変更されました（開始%.0f、初回受信%.3f、再受信%.3f）", minutes, b.Time, first, b.Received)
				return
			}
			continue
		}
		table[b.Time] = b
	}
}

// Prime は確定済みの過去場の5分足を日夜同じ順序で数値種に反映します。
//
// 引数: session/contract(string)、start/end(float64)、bars([]Bar)は当該過去場の5分足。
// 返り値: error。異限月の数値種は現限月へ混ぜません。
func (e *Engine) Prime(session, contract string, start, end float64, bars []Bar) error {
	if e.fault != nil {
		return e.fault
	}
	if e.started || !finite(start, end) || start <= 0 || start < e.historyEnd || end > e.start || end <= start || session == "" || contract == "" {
		return fmt.Errorf("199_02前史の時間順・範囲が不正")
	}
	e.historyEnd = end
	if contract != e.contract {
		return nil
	}
	if err := e.bank.StartSession(session, contract); err != nil {
		return err
	}
	children := make(map[float64]Bar, len(bars))
	for _, b := range bars {
		children[b.Time] = b
	}
	for close := start + 300; close+60 <= end; close += 300 {
		if err := e.publish(session, start, close, close+60, math.Inf(1), children); err != nil {
			return err
		}
	}
	return nil
}

// validPrice は正の有限OHLCと値の範囲を検査します。
//
// 引数: b(Bar)は確定足。返り値: boolは4価格が利用可能なら真です。
func validPrice(b Bar) bool {
	return finite(b.Open, b.High, b.Low, b.Close) && b.Low > 0 && b.Open >= b.Low && b.Open <= b.High && b.Close >= b.Low && b.Close <= b.High
}

// publish は現在までの子足から同時刻に完成した三尺度を公表します。
//
// 引数: session(string)、start/close/at/received(float64)は場と完成・観測時刻、children(map)は5分足。
// 返り値: error。価格欠測ではその尺度の数値種をリセットします。
func (e *Engine) publish(session string, start, close, at, received float64, children map[float64]Bar) error {
	for i, w := range widths {
		width := float64(w)
		if math.Mod(close-start, width) != 0 {
			continue
		}
		f := bg.ChartFrame{ID: fmt.Sprintf("%s/%d/%.0f", session, w, close), SessionID: session, Contract: e.contract, Width: w, Start: close - width, End: close, AvailableAt: close + 60, DeliveryAt: at, PriceKnown: true, VolumeKnown: true}
		for t := f.Start; t < close; t += 300 {
			b, ok := children[t]
			present := ok && b.Received <= received
			f.PriceKnown = f.PriceKnown && present && validPrice(b)
			f.VolumeKnown = f.VolumeKnown && present && b.VolumeKnown && finite(b.Volume) && b.Volume >= 0
			if t == f.Start {
				f.OHLC = OHLC{Open: b.Open, High: b.High, Low: b.Low, Close: b.Close}
			} else {
				f.OHLC.High = math.Max(f.OHLC.High, b.High)
				f.OHLC.Low = math.Min(f.OHLC.Low, b.Low)
				f.OHLC.Close = b.Close
			}
			f.Volume += b.Volume
		}
		if !f.PriceKnown {
			e.technical[i] = freshNumeric()
			f.OHLC = OHLC{}
		} else {
			x := e.technical[i].apply(f.OHLC, f.Start == start)
			f.Technical = bg.Technical{EMA8: x.EMA8, EMA21: x.EMA21, EMA8Delta: x.EMA8Delta, EMA21Delta: x.EMA21Delta, Gap: x.Gap, ATR: x.ATR, PreviousATR: x.PreviousATR, TR: x.TR, RSI: x.RSI, PreviousRSI: x.PreviousRSI, Histogram: x.Histogram, PreviousHistogram: x.PreviousHistogram}
		}
		if !f.VolumeKnown {
			f.Volume = 0
		}
		d, err := e.dmi[i].advance(chartBar{OHLC: f.OHLC, PriceKnown: f.PriceKnown})
		if err != nil {
			return err
		}
		p := bg.Publication{Stamp: bg.Stamp{Time: at, Index: e.sequence, Line: e.sequence + 1}, Frame: bg.Frame{Frame: f, DMI: bg.DMI{PlusDI: d.PlusDI, MinusDI: d.MinusDI, ADX: d.ADX, PreviousADX: d.PreviousADX}}}
		if err = e.bank.Add(p); err != nil {
			return err
		}
	}
	return nil
}

// OnBoard は原行で成熟した足を一度だけ配送し、主・補完の候補を評価します。
//
// 引数: q(Quote)は原価格時計と受信時計・現在値・最良気配。
// 返り値: Signalとbool。真は適格な判断原行、偽でもCancelPendingで既存予約の品質喪失を伝えます。
func (e *Engine) OnBoard(q Quote) (Signal, bool) {
	if e.fault != nil {
		return Signal{CancelPending: true}, false
	}
	if !finite(q.Time, q.Last) || q.Last <= 0 || q.Time < e.start || q.Time > e.end || q.Time < e.lastTime {
		return Signal{}, false
	}
	if !e.started {
		e.started = true
		e.fault = e.bank.StartSession(e.session, e.contract)
		if e.fault != nil {
			return Signal{CancelPending: true}, false
		}
	}
	e.sequence++
	e.lastTime = q.Time
	received := q.Received
	if received == 0 {
		received = q.Time
	}
	for e.nextFive+60 <= q.Time {
		e.fault = e.publish(e.session, e.start, e.nextFive, q.Time, received, e.five)
		if e.fault != nil {
			return Signal{CancelPending: true}, false
		}
		e.nextFive += 300
	}
	stamp := bg.Stamp{Time: q.Time, Index: e.sequence, Line: e.sequence + 1}
	delivered := false
	for e.nextMinute < e.end-300 && e.nextMinute+120 <= q.Time {
		t := e.nextMinute
		e.nextMinute += 60
		delivered = true
		b, ok := e.one[t]
		present := ok && b.Received <= received
		m := fx.Minute{ID: fmt.Sprintf("%s/%.0f", e.session, t), Session: e.session, Contract: e.contract, Start: t, End: t + 60, AvailableAt: t + 120, Stamp: stamp, PriceKnown: present && validPrice(b), VolumeKnown: present && b.VolumeKnown && finite(b.Volume) && b.Volume >= 0, Closed: present}
		if m.PriceKnown {
			m.OHLC = bg.OHLC{Open: b.Open, High: b.High, Low: b.Low, Close: b.Close}
		}
		if m.VolumeKnown {
			m.Volume = b.Volume
		}
		if len(e.minutes) == 4 {
			copy(e.minutes, e.minutes[1:])
			e.minutes = e.minutes[:3]
		}
		e.minutes = append(e.minutes, m)
	}
	if len(e.minutes) == 0 {
		return Signal{CancelPending: true}, false
	}
	last := e.minutes[len(e.minutes)-1]
	cancel := !last.PriceKnown || !last.Closed || q.Time >= last.End+120 || q.Time >= e.end-3900
	if !delivered || cancel {
		return Signal{CancelPending: cancel}, false
	}
	snapshot, err := e.bank.Current(bg.Quote{Time: q.Time, Index: e.sequence, Line: e.sequence + 1, Last: q.Last})
	if err != nil {
		e.fault = err
		return Signal{CancelPending: true}, false
	}
	normal := finite(q.Bid, q.Ask) && q.Bid > 0 && q.Ask > q.Bid
	pair, err := fx.Compute(fx.Input{Q0: fx.Quote{Time: q.Time, Index: e.sequence, Line: e.sequence + 1, Last: q.Last, Bid: q.Bid, Ask: q.Ask, QuoteOK: normal}, Snapshot: snapshot, Minutes: e.minutes})
	if err != nil {
		e.fault = err
		return Signal{CancelPending: true}, false
	}
	values := sides{row{}, row{}}
	for j, c := range columns {
		for i, x := range [2]*float64{pair.Buy.X[j], pair.Sell.X[j]} {
			if x != nil {
				values[i][c.Name] = *x
			}
		}
	}
	signal := e.policy.step(values, q, e.start)
	signal.ValidUntil = e.end - 3900
	return signal, true
}
