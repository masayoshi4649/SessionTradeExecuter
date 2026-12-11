package night553

import (
	"encoding/json"
	"math"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
)

const absorptionBars = 150 // 17:00から翌05:30までの五分区間数。

// absorptionBar の始値は境界直前の正常中値です。出来高は境界を含む半開区間で集計します。
type absorptionBar struct {
	Open, High, Low, Close float64
	Total, Buy, Sell       float64
	Last                   int64
	Anchored, Broken       bool
}

// absorptionBook は商品ごとに直前の物理行と判定に必要な五分区間を保持します。
type absorptionBook struct {
	Bars                              map[int]*absorptionBar
	LastRow, LastNormal               int64
	Mid, PrevBid, PrevAsk, PrevVolume float64
	HasVolume                         bool
}

// Addon は二商品の気配から522と524を生成し、それぞれ一夜の初回を一度だけ消費します。
type Addon struct {
	Start, USOpen       time.Time
	Books               map[Instrument]*absorptionBook
	Checked             int
	UsedFirst, UsedPost bool
}

// NewAddon は二指数の夜間開始からの集計を用意します。
//
// 引数 start, usOpen (time.Time) は大阪17時と米国現物寄付きで、休場の寄付きは零値です。
// 返り値 (*Addon) は当夜専用の状態です。
func NewAddon(start, usOpen time.Time) *Addon {
	return &Addon{Start: start, USOpen: usOpen, Books: map[Instrument]*absorptionBook{
		NK225: {Bars: make(map[int]*absorptionBar)}, TOPIX: {Bars: make(map[int]*absorptionBar)},
	}}
}

// hasVolume は原板で欠測した累積出来高と、有効なゼロ枚を区別します。
//
// 引数 q (Quote), b (controller.Board) は生の配信板です。返り値 (bool) は累積値の有無です。
func hasVolume(q Quote, b controller.Board) bool {
	if q.Volume != 0 || len(b.Raw) == 0 {
		return true
	}
	var raw struct{ TradingVolume *float64 }
	return json.Unmarshal(b.Raw, &raw) == nil && raw.TradingVolume != nil
}

// ObserveBook は物理行順に出来高の増分を直前の気配と照合します。
//
// 引数 q (Quote), b (controller.Board) は同じ時点のラージ板と元データです。返り値はありません。
func (a *Addon) ObserveBook(q Quote, b controller.Board) {
	book := a.Books[q.Product]
	t := q.At.Unix()
	index := int((t - a.Start.Unix()) / 300)
	if book == nil || !(q.Price > 0) || t < a.Start.Unix() || index >= absorptionBars || t < book.LastRow || index < a.Checked {
		return
	}
	window := book.Bars[index]
	if window == nil {
		window = &absorptionBar{}
		left := a.Start.Unix() + int64(index)*300
		if book.LastNormal != 0 && book.LastNormal < left && left-book.LastNormal <= 30 {
			window.Open, window.High, window.Low, window.Close = book.Mid, book.Mid, book.Mid, book.Mid
			window.Anchored = true
			window.Last = book.LastNormal
		}
		book.Bars[index] = window
	}
	has := hasVolume(q, b)
	if has && book.HasVolume {
		delta := q.Volume - book.PrevVolume
		if delta < 0 {
			window.Broken = true
		}
		if delta > 0 {
			window.Total += delta
			if book.PrevBid > 0 && t-book.LastRow <= 10 && b.TradingVolumeTime != "" && b.TradingVolumeTime == b.CurrentPriceTime {
				if q.Price >= book.PrevAsk {
					window.Buy += delta
				}
				if q.Price <= book.PrevBid {
					window.Sell += delta
				}
			}
		}
	} else {
		window.Broken = true
	}

	// ----------------------------------------
	book.LastRow, book.HasVolume, book.PrevVolume = t, has, q.Volume
	book.PrevBid, book.PrevAsk = 0, 0
	if q.Bid > 0 && q.Ask > q.Bid {
		mid := (q.Bid + q.Ask) / 2
		if window.Last != 0 && t-window.Last > 120 {
			window.Broken = true
		}
		window.Last, window.Close = t, mid
		window.High, window.Low = math.Max(window.High, mid), math.Min(window.Low, mid)
		book.LastNormal, book.Mid, book.PrevBid, book.PrevAsk = t, mid, q.Bid, q.Ask
	}
}

// complete は区間両端の30秒鮮度、気配空白、増分の欠測・逆行を確認します。
//
// 引数 bar (*absorptionBar), end (int64) は対象足と終了秒です。返り値は有効性 (bool) です。
func complete(bar *absorptionBar, end int64) bool {
	return bar != nil && bar.Anchored && !bar.Broken && end-bar.Last <= 30 && bar.Total > 0
}

// candidate は三本の基準量、非追随の偏り、五本目の突破と相手指数の同方向を確認します。
//
// 引数 product (Instrument), i (int) は商品と確認足。返り値は売買方向 (int) と偏り (float64) です。
func (a *Addon) candidate(product Instrument, i int) (int, float64) {
	other := NK225
	if product == NK225 {
		other = TOPIX
	}
	bars := a.Books[product].Bars
	end := a.Start.Unix() + int64(i+1)*300
	for offset := 0; offset < 5; offset++ {
		if !complete(bars[i-offset], end-int64(offset)*300) {
			return 0, 0
		}
	}
	partner := a.Books[other].Bars[i]
	if !complete(partner, end) {
		return 0, 0
	}
	x, y, z := bars[i-4].Total, bars[i-3].Total, bars[i-2].Total
	median := math.Max(math.Min(x, y), math.Min(math.Max(x, y), z))
	raw, confirm := bars[i-1], bars[i]
	dominance := math.Max(raw.Buy, raw.Sell)
	if raw.Total < median || 5*dominance < 3*raw.Total {
		return 0, 0
	}
	side := 1
	boundary := raw.High
	if raw.Buy > raw.Sell {
		side = -1
		boundary = raw.Low
	}
	if float64(side)*(raw.Close-raw.Open) < 0 || float64(side)*(confirm.Close-boundary) <= 0 || float64(side)*(partner.Close-partner.Open) <= 0 {
		return 0, 0
	}
	return side, dominance / raw.Total
}

// SignalsAt はその秒までに確認足が確定した初回通知を時系列で取り出します。
//
// 引数 at (time.Time) は受信済みの時計。返り値 ([]Signal) は元の通知秒を持つ候補です。
func (a *Addon) SignalsAt(at time.Time) []Signal {
	var signals []Signal
	for a.Checked < absorptionBars {
		i := a.Checked
		notice := a.Start.Add(time.Duration((i+1)*300+1) * time.Second)
		if notice.After(at) {
			break
		}
		a.Checked++
		if i >= 4 {
			post := !a.USOpen.IsZero() && !notice.Before(a.USOpen) && !a.UsedPost
			if !a.UsedFirst || post {
				sym := TOPIX
				side, best := a.candidate(TOPIX, i)
				if s, score := a.candidate(NK225, i); score > best {
					sym, side = NK225, s
				}
				if side != 0 {
					signals = append(signals, Signal{At: notice, Product: sym, Side: side, Source: absorption, Priority: 10, First522: !a.UsedFirst, Post524: post})
					a.UsedFirst = true
					if post {
						a.UsedPost = true
					}
				}
			}
		}
		for _, book := range a.Books {
			delete(book.Bars, i-4)
		}
	}
	return signals
}
