package runner

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
)

// newNamespace は保存状態ごとに一度生成する注文識別子の接頭辞を返します。
//
// 引数: なし。返り値: string は128ビットの乱数、errorは乱数取得失敗です。
func newNamespace() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

// productLockDirectory は保存先に依存しない同一商品運転のロック先を返します。
//
// 引数: cfg config.Config は検証済み設定です。返り値: stringは共通一時領域内のパスです。
// 同一OSユーザー・同一一時領域での排他です。別ホストやURL別名の同一口座は判別しません。
func productLockDirectory(cfg config.Config) string {
	u, _ := url.Parse(cfg.Controller.BaseURL)
	port := u.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		}
	}
	endpoint := strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
	_, market := cfg.Selected()
	key := sha256.Sum256([]byte(endpoint + "|" + market.Product + "|" + mode(cfg.Trading.DryRun)))
	return filepath.Join(os.TempDir(), "sessiontrader-product-locks", hex.EncodeToString(key[:]))
}

// acquireProductLock は同じ商品を別設定・別保存先で二重起動する操作を拒否します。
//
// 引数: cfg config.Config。返り値: *processLock と error。異なる商品は共存します。
func acquireProductLock(cfg config.Config) (*processLock, error) {
	lock, err := acquireLock(productLockDirectory(cfg))
	if err != nil {
		_, market := cfg.Selected()
		return nil, fmt.Errorf("同じcontroller・商品・運転モードの二重起動を拒否しました (%s): %w", market.Product, err)
	}
	return lock, nil
}

// ledgerLocks は運転中または手動解除中の台帳を他の運転・旧版移行から保護します。
type ledgerLocks struct {
	legacy, product, data, report, migrated *processLock
}

// acquire は通常の起動と手動解除で同じ順序のロックを取得します。
//
// 引数: cfg(config.Config)は商品・モード、base/data(string)はモードと運転別の保存先です。
// 返り値: error は同時運転・移行との競合または保存先の異常です。失敗時も呼出元でcloseします。
func (l *ledgerLocks) acquire(cfg config.Config, base, data string) error {
	var err error
	if l.legacy, err = acquireSharedLock(base); err != nil {
		return fmt.Errorf("旧版運転または移行処理との同時起動はできません: %w", err)
	}
	if l.product, err = acquireProductLock(cfg); err != nil {
		return err
	}
	if err = os.MkdirAll(data, 0700); err != nil {
		return err
	}
	if l.data, err = acquireLock(data); err != nil {
		return err
	}
	if l.report, err = acquireReportOwnerLock(cfg); err != nil {
		return err
	}
	_, market := cfg.Selected()
	l.migrated, err = acquireMigratedLegacyLock(filepath.Join(data, market.Product+".sqlite"), base)
	return err
}

// close は正常時と途中失敗時に、取得した台帳のロックを逆順で解放します。
//
// 引数: なし。返り値: なし。
func (l *ledgerLocks) close() {
	for _, lock := range []*processLock{l.migrated, l.report, l.data, l.product, l.legacy} {
		if lock != nil {
			_ = lock.Close()
		}
	}
}
