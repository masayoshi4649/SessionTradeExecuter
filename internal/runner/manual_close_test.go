package runner

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
)

// TestArchiveManualClose は実運転用の模擬台帳で、管理終了・再試行・別運転との排他を検査します。
//
// 引数: t(*testing.T)は試験です。
// 返り値: なし。
func TestArchiveManualClose(t *testing.T) {
	a, m, calls, now := integrationApp(t, "NK225", false)
	const product, token = "NK225micro", "停止する運転"
	path := filepath.Join(a.cfg.Path(a.cfg.Runtime.DataDirectory), "live", a.cfg.InstanceID(), product+".sqlite")
	if err := ArchiveManualClose(a.cfg, token, "停止理由", "画面"); err == nil {
		t.Fatal("初回運転前に解除できました")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("解除操作で台帳が新設されました: %v", err)
	}
	owned, err := execution.Open("", path, false, product, 10, 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owned.Close() })
	m.Manager = owned
	m.Saved.Namespace = token
	_, _ = mockOwnedPosition(t, a, m, now)
	m.Saved.Queue = []queuedSignal{{Created: now}}
	if err = a.checkpoint(m); err != nil {
		t.Fatal(err)
	}
	if err = owned.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var previous, trade []byte
	if err = db.QueryRow("SELECT state FROM snapshot WHERE id=1").Scan(&previous); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT body FROM trades").Scan(&trade); err != nil {
		t.Fatal(err)
	}

	// ----------------------------------------
	// 別運転・未確定注文・未反映約定・書込失敗では旧状態を保持します。
	lock, err := acquireProductLock(a.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = ArchiveManualClose(a.cfg, token, "停止理由", "画面"); err == nil {
		t.Fatal("別運転が商品ロックを保持する間に台帳を更新しました")
	}
	_ = lock.Close()
	if err = ArchiveManualClose(a.cfg, "異なる運転", "停止理由", "画面"); err == nil {
		t.Fatal("別運転の識別子で解除できました")
	}
	for _, query := range []string{
		"UPDATE snapshot SET state=json_set(state,'$.orders[0].status','unknown')",
		"UPDATE snapshot SET state=json_set(state,'$.ack_count',0)",
		"CREATE TRIGGER reject_archive BEFORE INSERT ON events WHEN NEW.kind='起動時状態切替' BEGIN SELECT RAISE(ABORT,'監査保存失敗'); END",
	} {
		if _, err = db.Exec(query); err != nil {
			t.Fatal(err)
		}
		var before, after string
		if err = db.QueryRow("SELECT state FROM snapshot").Scan(&before); err != nil {
			t.Fatal(err)
		}
		if err = ArchiveManualClose(a.cfg, token, "停止理由", "画面"); err == nil {
			t.Fatalf("未解決の注文・約定・保存失敗を無視しました: %s", query)
		}
		if err = db.QueryRow("SELECT state FROM snapshot").Scan(&after); err != nil || before != after {
			t.Fatalf("解除失敗時に台帳が変化しました: %v", err)
		}
		if _, err = db.Exec("UPDATE snapshot SET state=? WHERE id=1", previous); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("DROP TRIGGER reject_archive"); err != nil {
		t.Fatal(err)
	}

	// ----------------------------------------
	// 同じ解除を繰り返しても移管記録は一つで、旧状態・実約定本文が残ります。
	for range 2 {
		if err = ArchiveManualClose(a.cfg, token, "停止理由", "画面"); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	var archive struct {
		Previous json.RawMessage `json:"previous_state"`
		Metadata struct {
			Holdings []execution.Holding `json:"previous_holdings"`
			Reason   string              `json:"reason"`
			Source   string              `json:"source"`
			DryRun   bool                `json:"dryrun"`
		} `json:"metadata"`
	}
	var raw []byte
	if err = db.QueryRow("SELECT count(*),payload FROM events WHERE kind='起動時状態切替'").Scan(&count, &raw); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &archive); err != nil {
		t.Fatal(err)
	}
	if count != 1 || string(archive.Previous) != string(previous) || archive.Metadata.DryRun ||
		archive.Metadata.Reason != "停止理由" || archive.Metadata.Source != "画面" ||
		len(archive.Metadata.Holdings) != 1 || archive.Metadata.Holdings[0].HoldID != "mock-hold" {
		t.Fatal("監査記録に旧所有玉・旧状態・操作理由が残っていません")
	}
	var saved struct {
		Holdings map[string]execution.Holding `json:"holdings"`
		Orders   []json.RawMessage            `json:"orders"`
		Runtime  savedRuntime                 `json:"runtime_state"`
	}
	if err = db.QueryRow("SELECT state FROM snapshot").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Holdings) != 0 || len(saved.Orders) != 0 || saved.Runtime.Namespace != "" ||
		len(saved.Runtime.Queue) != 0 || len(saved.Runtime.Portfolio) != 0 {
		t.Fatal("解除後の台帳に旧所有玉または戦略が残っています")
	}
	var kept []byte
	if err = db.QueryRow("SELECT count(*),body FROM trades").Scan(&count, &kept); err != nil {
		t.Fatal(err)
	}
	if count != 1 || string(kept) != string(trade) || calls.Load() != 1 {
		t.Fatal("解除時に確定約定の本文・件数または注文の送信回数が変わりました")
	}
}
