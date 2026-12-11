package runner

import (
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// feedReferences はその商品の全時間帯で判断や履歴の同期に使うラージを選びます。
//
// 引数: cfg（config.Config）は単一商品の設定。返り値: []string は先頭を立会照合に使う市場一覧。
func feedReferences(cfg config.Config) []string {
	if rcOnly(cfg, "") {
		return []string{"NK225"}
	}
	return []string{"TOPIX", "NK225"}
}

// marketReferences は運転開始時に確定した参照市場を、板処理ごとに再計算せず返します。
//
// 引数: なし。返り値: []string は設定された全時間帯に必要な市場です。
func (a *app) marketReferences() []string {
	if len(a.references) > 0 {
		return a.references
	}
	return feedReferences(a.cfg)
}

// entryExpired はキュー滞留中にも各シグナルの固有期限と場末締切を検査します。
//
// 引数: m（*marketRuntime）は運転口座、s（strategy.Signal）は新規、now（time.Time）は実送信時計。
// 返り値: bool はこの時刻にもう新規を発注できないとき真です。
func entryExpired(m *marketRuntime, s strategy.Signal, now time.Time) bool {
	if !now.Before(entryDeadline(m)) {
		return true
	}
	return s.ValidUntil > 0 && seconds(now) >= s.ValidUntil
}

// entryDeadline は共通の運転締切と手法の新規締切の早い方を返します。
//
// 引数: m（*marketRuntime）は手法・立会情報。返り値: time.Time は新規禁止の開始時刻。
func entryDeadline(m *marketRuntime) time.Time {
	common := m.Saved.Plan.ForceClose
	if uses553(m) {
		if limit := m.Saved.Plan.End.Add(-16 * time.Minute); limit.Before(common) {
			return limit
		}
	}
	if m.Portfolio != nil && m.Portfolio.RC20 != nil {
		if limit := m.Saved.Plan.End.Add(-16 * time.Minute); limit.Before(common) {
			return limit
		}
	}
	return common
}

// closeDeadline は価格が途絶えても所有玉の返済を起動する時計です。
//
// 引数: m（*marketRuntime）は運転口座。返り値: time.Time は時計による返済要求の時刻。
func closeDeadline(m *marketRuntime) time.Time {
	common := m.Saved.Plan.ForceClose
	if uses553(m) {
		if limit := m.Saved.Plan.End.Add(-15 * time.Minute); limit.Before(common) {
			return limit
		}
	}
	if m.Portfolio != nil && m.Portfolio.RC20 != nil {
		if limit := m.Saved.Plan.End.Add(-16*time.Minute + time.Second); limit.Before(common) {
			return limit
		}
	}
	return common
}

// decisionReferences は実際の手法が判断に使う参照市場を返します。
//
// 引数: m（*marketRuntime）は運転口座。返り値: []string は価格の鮮度を要求するラージ市場。
func decisionReferences(m *marketRuntime) []string {
	if m.Portfolio != nil && m.Portfolio.RC20 != nil {
		return []string{"NK225"}
	}
	return []string{"TOPIX", "NK225"}
}
