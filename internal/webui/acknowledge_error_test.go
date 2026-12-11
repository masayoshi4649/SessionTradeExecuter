package webui

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/execution"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/journal"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/runner"
)

// TestAcknowledgeErrorFromProductCard は限月変更や残数不一致で停止した商品の解除と明示的なDryRun開始を画面と同じAPIで検査します。
//
// 引数: t(*testing.T)は一時設定と模擬運転を管理する試験です。
// 返り値: なし。
func TestAcknowledgeErrorFromProductCard(t *testing.T) {
	const product = "NK225mini"
	const endpoint = "/api/products/" + product + "/acknowledge-error"
	const modeEndpoint = "/api/products/" + product + "/mode"
	rcError := errors.New("RC20の日経ラージ限月が場中に変わりました。準備時=161120018、受信=162030018")
	for _, scenario := range []struct {
		name, mode, manualToken string
		cause                   error
	}{
		{"実運転の限月変更", "live", "", rcError},
		{"仮想運転の限月変更", "dryrun", "", rcError},
		{"手動決済を確認せずに残数不一致を解除", "live", "旧実運転", &runner.ManualCloseStopError{Token: "旧実運転", Message: "所有建玉の残数不一致"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			mode, reason := scenario.mode, scenario.cause.Error()
			m, runs := controlledManager(t)
			handler, err := NewHandler(m)
			if err != nil {
				t.Fatal(err)
			}
			setTestMode(t, m, "TOPIXmini", "dryrun")
			other := nextRun(t, runs)
			setTestMode(t, m, product, mode)
			old := nextRun(t, runs)
			path := filepath.Join(old.cfg.Path(old.cfg.Runtime.DataDirectory), mode, old.cfg.InstanceID(), product+".sqlite")
			var store *journal.Store
			var stopped json.RawMessage
			if mode == "live" {
				store, err = journal.Open(path, "")
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				stopped = json.RawMessage(`{"symbol":"NK225mini","orders":[{"status":"unknown"}],"holdings":{"所有玉":{"hold_id":"所有玉","quantity":2}}}`)
				if err = store.Save(stopped, nil); err != nil {
					t.Fatal(err)
				}
				old.publish(runner.Snapshot{Product: product, Pending: true, PendingError: "照合待ち", BuyQuantity: 2,
					Positions: []execution.Holding{{Product: product, HoldID: "所有玉", Quantity: 2}}})
			}
			old.finish <- scenario.cause
			until(t, func() bool { return m.State().Products[1].ErrorToken != "" })
			state := manualCloseHTTPState(t, handler)
			stop := state.Products[1]
			if stop.Error != reason || stop.ManualCloseToken != scenario.manualToken || stop.SettingsEditable {
				t.Fatal("運転エラーによる停止が画面に反映されていません", stop)
			}
			if mode == "live" && (stop.Snapshot == nil || !stop.Snapshot.Pending || len(stop.Snapshot.Positions) != 1) {
				t.Fatal("停止時に未確定注文と所有建玉が表示されていません", stop.Snapshot)
			}
			res := apiRequest(t, handler, http.MethodPut, modeEndpoint, state.CSRFToken, map[string]string{"mode": "dryrun", "revision": state.SettingsRevision})
			if res.Code != http.StatusConflict {
				t.Fatal("明示解除前にDryRunを受け付けました", res.Code)
			}

			// ----------------------------------------
			// 誤った確認操作では、停止識別子・設定版・所有状態を保持します。
			for _, test := range []struct {
				path, csrf, token, revision string
				status                      int
			}{
				{endpoint, "", stop.ErrorToken, state.SettingsRevision, http.StatusForbidden},
				{"/api/products/TOPIXmini/acknowledge-error", state.CSRFToken, stop.ErrorToken, state.SettingsRevision, http.StatusConflict},
				{endpoint, state.CSRFToken, "別の停止", state.SettingsRevision, http.StatusConflict},
				{endpoint, state.CSRFToken, stop.ErrorToken, "以前の設定", http.StatusConflict},
			} {
				res = apiRequest(t, handler, http.MethodPost, test.path, test.csrf, map[string]string{"token": test.token, "revision": test.revision})
				now := manualCloseHTTPState(t, handler)
				if res.Code != test.status || now.SettingsRevision != state.SettingsRevision || !reflect.DeepEqual(stop, now.Products[1]) {
					t.Fatal("対象外の確認で停止状態が変わりました", test.path, res.Code, res.Body.String())
				}
			}

			// ----------------------------------------
			request := map[string]string{"token": stop.ErrorToken, "revision": state.SettingsRevision}
			res = apiRequest(t, handler, http.MethodPost, endpoint, state.CSRFToken, request)
			var result struct {
				State    State
				Settings config.WebSettings
			}
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.State.Products) != 5 || len(result.Settings.Instruments) != 5 {
				t.Fatal("停止解除の確定結果を取得できません", res.Code, res.Body.String())
			}
			cleared := result.State.Products[1]
			if cleared.ErrorToken != "" || cleared.ManualCloseToken != "" || cleared.Error != "" || cleared.Mode != "off" || cleared.ActiveMode != "off" ||
				cleared.Enabled || cleared.Pending || !cleared.SettingsEditable || !reflect.DeepEqual(cleared.Snapshot, stop.Snapshot) {
				t.Fatal("停止時の建玉・注文表示を保ったままOFFに戻りません", cleared)
			}
			if store != nil {
				var kept json.RawMessage
				if _, err = store.Load(&kept); err != nil || string(kept) != string(stopped) {
					t.Fatal("汎用解除で未確定注文または所有玉を変更しました", err)
				}
			} else if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("運転開始前の停止を解除した際に台帳を新設しました", err)
			}
			if result.Settings.Instruments[1].Mode != "off" || result.State.Products[4].ActiveMode != "dryrun" ||
				!other.control.Enabled() || other.control.DetachStopRequested() {
				t.Fatal("停止した商品以外の運転にも影響しています", result.State.Products[4])
			}
			loaded, err := config.Load(filepath.Join(old.cfg.Root, "conf"))
			if err != nil || config.ModeOf(loaded.Instruments[1], loaded.Trading.DryRun) != "off" || config.ModeOf(loaded.Instruments[4], loaded.Trading.DryRun) != "dryrun" {
				t.Fatal("解除後のOFFまたは他商品のDryRunが設定に保存されていません", err)
			}
			request["revision"] = result.Settings.Revision
			res = apiRequest(t, handler, http.MethodPost, endpoint, state.CSRFToken, request)
			if res.Code != http.StatusConflict {
				t.Fatal("同じ停止の重複解除を受理しました", res.Code)
			}
			select {
			case <-runs:
				t.Fatal("停止解除だけで新しい運転を開始しました")
			default:
			}

			// ----------------------------------------
			res = apiRequest(t, handler, http.MethodPut, modeEndpoint, state.CSRFToken, map[string]string{"mode": "dryrun", "revision": result.Settings.Revision})
			if res.Code != http.StatusOK {
				t.Fatal("明示DryRunを開始できません", res.Code, res.Body.String())
			}
			next := nextRun(t, runs)
			if !next.cfg.Trading.DryRun || next.control == old.control || !next.control.Enabled() {
				t.Fatal("新しいDryRunの制御器を取得できません")
			}
			next.finish <- errors.New(reason)
			until(t, func() bool { return m.State().Products[1].ErrorToken != "" })
			newState := manualCloseHTTPState(t, handler)
			request["revision"] = newState.SettingsRevision
			res = apiRequest(t, handler, http.MethodPost, endpoint, state.CSRFToken, request)
			if res.Code != http.StatusConflict || newState.Products[1].ErrorToken == stop.ErrorToken || m.State().Products[1].Error != reason {
				t.Fatal("初回の確認で次の停止が解除されました", res.Code)
			}
		})
	}
}
