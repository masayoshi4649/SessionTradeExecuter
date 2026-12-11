package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/journal"
)

// ArchiveManualClose は停止済みの実運転について、旧状態の監査記録と所有管理の終了を確定します。
//
// 引数: cfg(config.Config)は停止した商品の設定、token/reason/source(string)は運転識別子・停止理由・操作元です。
// 返り値: error は運転識別・排他・台帳照合・保存の失敗です。確定後の同じ解除要求は成功を返します。
func ArchiveManualClose(cfg config.Config, token, reason, source string) error {
	if cfg.Trading.DryRun || token == "" || reason == "" {
		return errors.New("手動決済の解除には実運転の識別子と停止理由が必要です")
	}
	_, market := cfg.Selected()
	if config.Reference(market.Product) == "" {
		return errors.New("停止した商品の実台帳を特定できません")
	}
	base := filepath.Join(cfg.Path(cfg.Runtime.DataDirectory), "live")
	data := filepath.Join(base, cfg.InstanceID())
	path := filepath.Join(data, market.Product+".sqlite")
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("停止した商品の実台帳を確認できません: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("停止した商品の実台帳が通常ファイルではありません")
	}

	// ----------------------------------------
	// 同じ運転ロックの内側で既存台帳を開き、別の運転が先に始まっていないことを確認します。
	var locks ledgerLocks
	defer locks.close()
	if err = locks.acquire(cfg, base, data); err != nil {
		return err
	}
	store, err := journal.OpenExisting(path)
	if err != nil {
		return err
	}
	err = execution.ArchiveManualClose(store, market.Product, token, reason, source)
	return errors.Join(err, store.Close())
}
