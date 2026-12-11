package webui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/runner"
)

// testConfig は実通信をしない5商品設定を一時領域に読み込みます。
//
// 引数: t(*testing.T)。返り値: config.Config。
func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "conf")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	text.WriteString("[web]\nhost='127.0.0.1'\nport=8090\n[trading]\ndryrun=true\n")
	for _, code := range []string{"NK225", "NK225mini", "NK225micro", "TOPIX", "TOPIXmini"} {
		day, night := "TG04", "TG04"
		if config.Reference(code) == "TOPIX" {
			day, night = "T06", "T04"
		}
		text.WriteString("[[instruments]]\nproduct='" + code + "'\nmax_per_side=10\nenabled=false\nday='" + day + "'\nnight='" + night + "'\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.toml"), []byte(text.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// until は非同期通知を短い上限内で待ちます。
//
// 引数: t(*testing.T)、condition(func()bool)。返り値: なし。
func until(t *testing.T, condition func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("非同期処理が完了しませんでした")
}

// TestIndependentOffKeepsAuditUntilDetached は5商品を同時に管理し、OFFの取消照合中は旧所有情報が残ることを検査します。
//
// 引数: t(*testing.T)。返り値: なし。実APIへは接続しません。
func TestIndependentOffKeepsAuditUntilDetached(t *testing.T) {
	cfg := testConfig(t)
	var calls atomic.Int32
	controls := make(chan *runner.Control, 5)
	m, err := NewManager(cfg, func(ctx context.Context, c config.Config, control *runner.Control, publish func(runner.Snapshot)) error {
		calls.Add(1)
		_, market := c.Selected()
		publish(runner.Snapshot{Product: market.Product, BuyQuantity: 2, RealizedYen: 1234})
		controls <- control
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.StartConfigured(); err != nil || calls.Load() != 0 {
		t.Fatal("初期OFFで売買を始めました", err)
	}
	for _, item := range cfg.Instruments {
		if err = m.SetEnabled(item.Product, true, "試験"); err != nil {
			t.Fatal(err)
		}
	}
	until(t, func() bool { return len(controls) == 5 })
	if err = m.SetEnabled("NK225mini", false, "試験"); err != nil {
		t.Fatal(err)
	}
	s := m.State()
	for _, p := range s.Products {
		if p.Snapshot == nil || p.Snapshot.BuyQuantity != 2 {
			t.Fatal("保有状態が消えました", p)
		}
		if p.Enabled != (p.Product != "NK225mini") {
			t.Fatal("他商品のON/OFFが変わりました", p)
		}
	}
	if err = m.SetEnabled("NK225mini", true, "試験"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 5 {
		t.Fatal("旧運転の終了前に新しい運転を開始しました")
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if m.SetEnabled("NK225mini", true, "試験") == nil {
		t.Fatal("終了後の新規を許可しました")
	}
	raw, err := os.ReadFile(filepath.Join(cfg.Root, "log", "web", "操作.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var value map[string]any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatal("操作記録が不正です", err)
		}
	}
}

// TestWorkerFailureIsVisibleAndDoesNotRestart は一商品の故障が他商品を止めず、自動再送もしないことを検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestWorkerFailureIsVisibleAndDoesNotRestart(t *testing.T) {
	cfg := testConfig(t)
	m, err := NewManager(cfg, func(ctx context.Context, c config.Config, _ *runner.Control, _ func(runner.Snapshot)) error {
		_, market := c.Selected()
		if market.Product == "NK225mini" {
			return errors.New("照合不整合の試験")
		}
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_ = m.SetEnabled("NK225mini", true, "試験")
	_ = m.SetEnabled("TOPIXmini", true, "試験")
	until(t, func() bool { return m.State().Products[1].Error != "" })
	if m.SetEnabled("NK225mini", true, "試験") == nil {
		t.Fatal("結果不明の運転を自動再起動しました")
	}
	if !m.State().Products[4].Enabled {
		t.Fatal("他商品が停止しました")
	}
	if m.Close() == nil {
		t.Fatal("商品の終了エラーが消えました")
	}
}

// TestAuditFailureStillAllowsOff は記録先障害でも新規の停止を妨げないことを検査します。
//
// 引数: t(*testing.T)。返り値: なし。ONは記録不能なら拒否します。
func TestAuditFailureStillAllowsOff(t *testing.T) {
	m, err := NewManager(testConfig(t), func(ctx context.Context, _ config.Config, _ *runner.Control, _ func(runner.Snapshot)) error {
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.SetEnabled("NK225mini", true, "試験"); err != nil {
		t.Fatal(err)
	}
	if err = m.audit.Close(); err != nil {
		t.Fatal(err)
	}
	if err = m.SetEnabled("NK225mini", false, "試験"); err == nil {
		t.Fatal("保存失敗を隠しました")
	}
	if m.State().Products[1].Enabled || m.products[1].control.Enabled() {
		t.Fatal("記録障害でOFFを拒否しました")
	}
	if m.SetEnabled("NK225mini", true, "試験") == nil {
		t.Fatal("記録できないONを許可しました")
	}
}

// TestAcknowledgeAfterAuditRecovery は終了記録を書けなかった運転を、記録先の復旧後に解除できることを検査します。
//
// 引数: t(*testing.T)は一時フォルダと模擬運転を管理します。
// 返り値: なし。障害中の解除要求は元の停止を保持し、復旧後の再試行でOFFを確定します。
func TestAcknowledgeAfterAuditRecovery(t *testing.T) {
	m, runs := controlledManager(t)
	setTestMode(t, m, "NK225mini", "dryrun")
	run := nextRun(t, runs)
	setTestMode(t, m, "NK225mini", "off")
	path := m.audit.Name()
	if err := m.audit.Close(); err != nil {
		t.Fatal(err)
	}
	run.finish <- nil
	until(t, func() bool { return m.State().Products[1].ErrorToken != "" })
	stopped := m.State().Products[1]
	if !strings.Contains(stopped.Error, "運転終了記録の保存失敗") {
		t.Fatal("操作記録を保存できなかった理由が見えません", stopped)
	}
	if err := m.AcknowledgeError(stopped.Product, stopped.ErrorToken, stopped.SettingsRevision, "試験"); err == nil {
		t.Fatal("記録先の障害中に解除しました")
	}
	if current := m.State().Products[1]; current.Error != stopped.Error || current.ErrorToken != stopped.ErrorToken {
		t.Fatal("再試行に必要な停止情報を失いました", current)
	}

	// ----------------------------------------
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	m.operation.Lock()
	m.audit = file
	m.operation.Unlock()
	if err := m.AcknowledgeError(stopped.Product, stopped.ErrorToken, stopped.SettingsRevision, "試験"); err != nil {
		t.Fatal(err)
	}
	if current := m.State().Products[1]; current.Error != "" || current.ErrorToken != "" || !current.SettingsEditable || current.Mode != "off" {
		t.Fatal("記録先の復旧後にOFFへ戻れません", current)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "エラー停止解除要求") || !strings.Contains(string(raw), stopped.ErrorToken) || !strings.Contains(string(raw), "運転終了記録の保存失敗") {
		t.Fatal("元の障害と解除要求を記録していません", err)
	}
}

// TestAcknowledgeAfterFailedOff は運転中・待機中のOFF保存失敗を、停止後に画面から解除できることを検査します。
//
// 引数: t(*testing.T)は一時設定と模擬運転を管理します。
// 返り値: なし。保存先の復旧まで停止識別子と停止理由を保持します。
func TestAcknowledgeAfterFailedOff(t *testing.T) {
	for _, mode := range []string{"off", "dryrun"} {
		t.Run(mode, func(t *testing.T) {
			m, runs := controlledManager(t)
			var run managedTestRun
			if mode == "dryrun" {
				setTestMode(t, m, "NK225mini", mode)
				run = nextRun(t, runs)
			}
			revision := m.State().SettingsRevision
			dir := filepath.Join(m.cfg.Root, "conf")
			if err := os.Rename(dir, dir+".退避"); err != nil {
				t.Fatal(err)
			}
			if err := m.SetMode("NK225mini", "off", revision, "試験"); err == nil {
				t.Fatal("OFFの保存失敗を通知しませんでした")
			}
			if err := m.SetMode("TOPIXmini", "off", revision, "試験"); err == nil {
				t.Fatal("別商品のOFFの保存失敗を通知しませんでした")
			}
			other := m.State().Products[4]
			if other.ErrorToken == "" {
				t.Fatal("別商品の停止識別子がありません")
			}
			if mode == "dryrun" {
				if current := m.State().Products[1]; !current.Pending || current.ErrorToken != "" {
					t.Fatal("運転終了前に解除を許可しました", current)
				}
				run.finish <- nil
			}
			until(t, func() bool { return m.State().Products[1].ErrorToken != "" })
			stopped := m.State().Products[1]
			if err := m.AcknowledgeError(stopped.Product, stopped.ErrorToken, revision, "試験"); err == nil {
				t.Fatal("OFFを保存できない状態で解除しました")
			}
			if current := m.State().Products[1]; current.Error != stopped.Error || current.ErrorToken != stopped.ErrorToken || current.Enabled {
				t.Fatal("停止理由と再試行用の識別子を失いました", current)
			}

			// ----------------------------------------
			if err := os.Rename(dir+".退避", dir); err != nil {
				t.Fatal(err)
			}
			if err := m.AcknowledgeError(stopped.Product, stopped.ErrorToken, revision, "試験"); err != nil {
				t.Fatal(err)
			}
			if current := m.State().Products[1]; !current.SettingsEditable || current.ErrorToken != "" || current.Mode != "off" {
				t.Fatal("保存先の復旧後も停止を解除できません", current)
			}
			if current := m.State().Products[4]; current.ErrorToken != other.ErrorToken || current.Error != other.Error {
				t.Fatal("別商品の停止まで解除しました", current)
			}
			setTestMode(t, m, "TOPIXmini", "off")
			if current := m.State().Products[4]; current.Error != "" || current.ErrorToken != "" || !current.SettingsEditable {
				t.Fatal("対象商品のOFF再保存で保存失敗を解消できません", current)
			}
		})
	}
}
