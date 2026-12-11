// Package night553 は二指数の板を使う研究553のナイト口座を管理します。
package night553

import "time"

// Instrument は売買対象の原指数を表します。
type Instrument string

const (
	NK225 Instrument = "NK225"
	TOPIX Instrument = "TOPIX"
)

// Quote は当該指数のラージ板の価格時計と、その時点の板・約定・累積出来高です。
type Quote struct {
	At                                        time.Time
	Product                                   Instrument
	Bid, Ask, BidSize, AskSize, Price, Volume float64
}

// Signal は新規を評価する時点で確定した方向・枝・TOPIX保護の基準価格です。
type Signal struct {
	At                        time.Time
	Product                   Instrument
	Side                      int
	Source                    string
	Priority, Rank            int
	Center                    float64
	First522, Post524, Vetoed bool
}

const (
	absorption = "吸収後の両商品反転518"
	topixPre   = "米前逆張り"
	topixPost  = "米後379逆張り"
	largeOpen  = "米寄り大幅順行342"
	mediumOpen = "米寄り中幅押戻し反対370"
)
