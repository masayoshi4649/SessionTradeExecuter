package execution

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/journal"
)

// ArchiveManualClose は識別子が一致する停止済みの実運転を、旧所有玉・未送信判断の全量を監査保存して終了します。
//
// 引数: store(*journal.Store)は呼出元が運転ロックを確保した既存台帳、product/token/reason/source(string)は商品・運転識別子・停止理由・操作元です。
// 返り値: error は別運転・未確定注文・未反映約定・保存失敗です。同じ運転の解除を再試行しても移管記録は増えません。
func ArchiveManualClose(store *journal.Store, product, token, reason, source string) error {
	m := &Manager{store: store}
	var err error
	if m.trades, err = store.Load(&m.state); err != nil {
		return err
	}
	if token == "" || m.state.Symbol != product || m.state.DryRun {
		return errors.New("対象商品の実運転台帳を特定できません")
	}
	var runtime struct {
		Namespace           string `json:"namespace,omitempty"`
		ManualCloseToken    string `json:"manual_close_token,omitempty"`
		LegacyDataDirectory string `json:"legacy_data_directory,omitempty"`
	}
	if err = json.Unmarshal(m.state.RuntimeState, &runtime); err != nil {
		return fmt.Errorf("停止した運転状態を確認できません: %w", err)
	}
	if m.state.AckCount != len(m.trades) {
		return errors.New("約定の反映位置が確定約定数と一致しないため解除できません")
	}
	if runtime.Namespace == "" && runtime.ManualCloseToken == token && len(m.state.Holdings) == 0 && len(m.state.Orders) == 0 {
		return nil
	}
	if runtime.Namespace != token || runtime.ManualCloseToken != "" {
		return errors.New("台帳の運転識別子が停止時と異なるため解除できません")
	}
	for _, order := range m.state.Orders {
		if order == nil || (order.Status != "done" && order.Status != "rejected") {
			return errors.New("未確定または状態不明の注文があるため解除できません")
		}
	}
	for id, holding := range m.state.Holdings {
		if holding == nil || id == "" || holding.HoldID != id || holding.Quantity < 0 {
			return errors.New("停止した運転の所有建玉を確認できません")
		}
	}
	if len(m.Positions()) == 0 {
		return errors.New("手動決済の確認対象となる所有建玉がありません")
	}

	// ----------------------------------------
	// 運転識別子の代わりに解除済み識別子を残し、移行元のロックに必要な情報だけを引き継ぎます。
	runtime.Namespace, runtime.ManualCloseToken = "", token
	stopped, err := json.Marshal(runtime)
	if err != nil {
		return err
	}
	next := savedState{Symbol: product, Multiplier: m.state.Multiplier, MaxPosition: m.state.MaxPosition,
		Holdings: map[string]*Holding{}, AckCount: len(m.trades), RuntimeState: stopped}
	return m.archiveOwnership(next, map[string]any{"operation": "手動決済によるエラー解除", "previous_namespace": token,
		"reason": reason, "source": source})
}
