package webui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/journal"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/runner"
)

// manualCloseHTTPState は商品カードが取得する停止理由と操作用トークンを読み取ります。
//
// 引数: t(*testing.T)は試験、handler(http.Handler)は模擬運転のWeb APIです。
// 返り値: Stateは公開された商品状態と版番号です。
func manualCloseHTTPState(t *testing.T, handler http.Handler) State {
	t.Helper()
	res := apiRequest(t, handler, http.MethodGet, "/api/state", "", nil)
	var state State
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &state) != nil || state.CSRFToken == "" {
		t.Fatal("商品状態を取得できません", res.Code, res.Body.String())
	}
	return state
}

// TestAcknowledgeManualClose は対象の停止を一度だけ解除し、明示的な再開までOFFを保持することを確認します。
//
// 引数: t(*testing.T)は模擬運転と一時台帳を管理します。
// 返り値: なし。確認済みの新規約定は商品別の実運転用パスを一時領域に作って検査します。
func TestAcknowledgeManualClose(t *testing.T) {
	m, runs := controlledManager(t)
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("手動解除が取引APIへ接続しました: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broker.Close()
	settings, err := m.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Controller.BaseURL = broker.URL
	if err = m.UpdateSettings(settings, "模擬API"); err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(m)
	if err != nil {
		t.Fatal(err)
	}
	setTestMode(t, m, "TOPIXmini", "dryrun")
	other := nextRun(t, runs)
	setTestMode(t, m, "NK225mini", "live")
	old := nextRun(t, runs)

	database := filepath.Join(old.cfg.Path(old.cfg.Runtime.DataDirectory), "live", old.cfg.InstanceID(), "NK225mini.sqlite")
	store, err := journal.Open(database, "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	holding := execution.Holding{Product: "NK225mini", Session: "2026-12-01_Day", HoldID: "所有玉", Owner: "core", ContractSymbol: "試験限月",
		Side: "buy", Quantity: 2, Price: 55000, OpenedAt: time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC), EntryIntentID: "新規注文"}
	trades := []journal.Trade{{ID: "新規約定", At: holding.OpenedAt, Session: holding.Session, Product: holding.Product, Symbol: holding.Product,
		HoldID: holding.HoldID, ExecutionID: holding.HoldID, ClientOrderID: holding.EntryIntentID, Owner: holding.Owner,
		TradeType: "new", Side: holding.Side, Quantity: holding.Quantity, Price: holding.Price}}
	stopped := map[string]any{
		"symbol": holding.Product, "dryrun": false, "multiplier": old.cfg.Products[holding.Product].PointValue, "max_position": 10,
		"runtime_state": map[string]any{"version": 1, "namespace": "初回運転", "Plan": map[string]string{"id": holding.Session}},
		"holdings":      map[string]execution.Holding{holding.HoldID: holding}, "orders": []any{}, "ack_count": len(trades),
	}
	if err = store.Save(stopped, trades); err != nil {
		t.Fatal(err)
	}

	// ----------------------------------------
	old.publish(runner.Snapshot{Product: holding.Product, Session: holding.Session, BuyQuantity: holding.Quantity, Positions: []execution.Holding{holding}})
	old.finish <- &runner.ManualCloseStopError{Token: "初回運転", Message: "所有玉の残数不一致: 台帳2枚・口座1枚"}
	until(t, func() bool { return m.State().Products[1].ManualCloseToken != "" })
	state := manualCloseHTTPState(t, handler)
	token := state.Products[1].ManualCloseToken
	if token == "" {
		t.Fatal("対象商品の解除識別子を取得できません")
	}
	const path = "/api/products/NK225mini/acknowledge-manual-close"
	request := map[string]string{"token": token, "revision": state.SettingsRevision}
	for _, test := range []struct {
		name, path, csrf, token, revision string
	}{
		{"操作用トークンなし", path, "", token, state.SettingsRevision},
		{"別商品", "/api/products/TOPIXmini/acknowledge-manual-close", state.CSRFToken, token, state.SettingsRevision},
		{"別の停止", path, state.CSRFToken, "別の運転", state.SettingsRevision},
		{"古い設定版", path, state.CSRFToken, token, "古い版"},
	} {
		res := apiRequest(t, handler, http.MethodPost, test.path, test.csrf, map[string]string{"token": test.token, "revision": test.revision})
		if res.Code < 400 || res.Code >= 500 || m.State().Products[1].Error == "" || m.State().SettingsRevision != state.SettingsRevision {
			t.Fatal("停止解除の拒否が不正です", test.name, res.Code, res.Body.String())
		}
	}

	// ----------------------------------------
	res := apiRequest(t, handler, http.MethodPost, path, state.CSRFToken, request)
	var result struct {
		State    State
		Settings config.WebSettings
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.State.Products) != 5 || len(result.Settings.Instruments) != 5 {
		t.Fatal("停止解除の確定結果を取得できません", res.Code, res.Body.String())
	}
	cleared := result.State.Products[1]
	if cleared.Mode != "off" || cleared.ActiveMode != "off" || cleared.Enabled || cleared.Error != "" || cleared.ManualCloseToken != "" || !cleared.SettingsEditable {
		t.Fatal("解除後の対象商品がOFF・編集可能になっていません", cleared)
	}
	if result.Settings.Instruments[1].Mode != "off" || !other.control.Enabled() || other.control.DetachStopRequested() || !result.State.Products[4].Enabled {
		t.Fatal("対象商品だけをOFFにできませんでした", result.State.Products[4])
	}
	loaded, err := config.Load(filepath.Join(old.cfg.Root, "conf"))
	if err != nil || config.ModeOf(loaded.Instruments[1], loaded.Trading.DryRun) != "off" || config.ModeOf(loaded.Instruments[4], loaded.Trading.DryRun) != "dryrun" {
		t.Fatal("再起動後のモードが不正です", err)
	}
	var saved struct {
		Holdings map[string]execution.Holding
	}
	got, err := store.Load(&saved)
	if err != nil || len(saved.Holdings) != 0 || !reflect.DeepEqual(got, trades) {
		t.Fatal("旧建玉の管理終了後の残数または確定約定が不正です", saved, got, err)
	}
	select {
	case <-runs:
		t.Fatal("解除だけで運転を再開しました")
	default:
	}
	request["revision"] = result.Settings.Revision
	if res = apiRequest(t, handler, http.MethodPost, path, state.CSRFToken, request); res.Code != http.StatusConflict {
		t.Fatal("同じ停止の重複解除を受け付けました", res.Code)
	}

	// ----------------------------------------
	setTestMode(t, m, "NK225mini", "live")
	next := nextRun(t, runs)
	if next.control == old.control || next.cfg.Trading.DryRun {
		t.Fatal("明示ONで新しい実取引運転を開始できません")
	}
	next.finish <- &runner.ManualCloseStopError{Token: "次回運転", Message: "次回の残数不一致"}
	until(t, func() bool { return m.State().Products[1].ManualCloseToken != "" })
	state = manualCloseHTTPState(t, handler)
	request["revision"] = state.SettingsRevision
	res = apiRequest(t, handler, http.MethodPost, path, state.CSRFToken, request)
	if res.Code != http.StatusConflict || state.Products[1].ManualCloseToken == token || m.State().Products[1].Error == "" {
		t.Fatal("古いカードの再送から新しい停止を保護できません", res.Code)
	}
}

// TestManualCloseKeepsFailure は対象外の停止、操作記録の保存失敗、台帳欠損で停止状態が保たれることを確認します。
//
// 引数: t(*testing.T)は実口座への接続を行わない試験です。
// 返り値: なし。
func TestManualCloseKeepsFailure(t *testing.T) {
	for _, test := range []struct {
		name       string
		cause      error
		closeAudit bool
	}{
		{"別のエラー", errors.New("所有玉の残数不一致: 台帳2枚・口座1枚"), false},
		{"操作記録の保存失敗", &runner.ManualCloseStopError{Token: "試験運転", Message: "所有玉の残数不一致"}, true},
		{"所有台帳の欠損", &runner.ManualCloseStopError{Token: "試験運転", Message: "所有玉の残数不一致"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, runs := controlledManager(t)
			handler, err := NewHandler(m)
			if err != nil {
				t.Fatal(err)
			}
			setTestMode(t, m, "NK225mini", "live")
			run := nextRun(t, runs)
			run.finish <- test.cause
			_, manual := test.cause.(*runner.ManualCloseStopError)
			until(t, func() bool {
				product := m.State().Products[1]
				return product.Error != "" && (!manual || product.ManualCloseToken != "")
			})
			state := manualCloseHTTPState(t, handler)
			token := state.Products[1].ManualCloseToken
			if test.closeAudit {
				// 終了記録の保存が済んでから、解除要求の同期保存だけを失敗させます。
				m.operation.Lock()
				err = m.audit.Close()
				m.operation.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			} else if !manual {
				if token != "" {
					t.Fatal("通常の停止エラーにも解除識別子が発行されました")
				}
				token = "試験運転"
			}

			// ----------------------------------------
			res := apiRequest(t, handler, http.MethodPost, "/api/products/NK225mini/acknowledge-manual-close", state.CSRFToken, map[string]string{"token": token, "revision": state.SettingsRevision})
			actual := m.State().Products[1]
			if res.Code < 400 || actual.Error == "" || actual.Enabled || actual.ManualCloseToken != state.Products[1].ManualCloseToken {
				t.Fatal("解除できないエラーが解除されました", res.Code, res.Body.String())
			}
		})
	}
}
