package runner

import "time"

// newQueueExpired は553の通知翌秒〜30秒を、受信時点で始まる通常の送信待ち期限と区別する。
//
// 引数は商品運転 m（*marketRuntime）、発注待ち item（queuedSignal）、時計 now（time.Time）、通常期限 seconds（float64）。
// 返り値は新規を失効させるか（bool）。送信済み注文の照合は実注文期限に従う。
func newQueueExpired(m *marketRuntime, item queuedSignal, now time.Time, seconds float64) bool {
	if uses553(m) && item.Signal.ValidUntil > 0 {
		return now.Unix() >= int64(item.Signal.ValidUntil)
	}
	return now.Sub(item.Created) > duration(seconds)
}
