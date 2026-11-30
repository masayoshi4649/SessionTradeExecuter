package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/runner"
)

// TestRC20PointsRESTPersistence は日経225の3商品で同じ日中手法と個別の枚数上限を保存・復元します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20PointsRESTPersistence(t *testing.T) {
	m, _ := controlledManager(t)
	handler, err := NewHandler(m)
	if err != nil {
		t.Fatal(err)
	}
	res := apiRequest(t, handler, http.MethodGet, "/api/state", "", nil)
	var state State
	if err := json.Unmarshal(res.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}

	// ----------------------------------------
	windows := []config.MethodWindow{{ID: "day", Session: "Day", Start: "SESSION_START", End: "SESSION_END", Method: "NK225_RC20_POINTS"}}
	limits := map[string]int{"NK225": 2, "NK225mini": 1, "NK225micro": 20}
	for product, limit := range limits {
		body := map[string]any{"revision": m.State().SettingsRevision, "max_per_side": limit, "windows": windows}
		res := apiRequest(t, handler, http.MethodPut, "/api/products/"+product+"/settings", state.CSRFToken, body)
		if res.Code != http.StatusOK {
			t.Fatalf("%sの日中手法の保存に失敗しました: %d %s", product, res.Code, res.Body.String())
		}
	}

	// ----------------------------------------
	loaded, err := config.Load(m.cfg.Path("conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range loaded.Instruments {
		if limit, ok := limits[item.Product]; ok {
			if !slices.Equal(item.Windows, windows) || item.MaxPerSide != limit || config.ModeOf(item, loaded.Trading.DryRun) != "off" {
				t.Fatal("保存した日中手法・上限・モードを復元できません", item)
			}
			delete(limits, item.Product)
		}
	}
	if len(limits) != 0 {
		t.Fatal("日経225の商品設定を復元できません", limits)
	}
}

// TestWindowRESTPersistenceAndRunningRejection は時間帯保存と旧画面・稼働中変更の拒否を実通信なしで確認します。
//
// 引数: t(*testing.T)は試験。返り値: なし。
func TestWindowRESTPersistenceAndRunningRejection(t *testing.T) {
	cfg := testConfig(t)
	m, err := NewManager(cfg, func(ctx context.Context, c config.Config, control *runner.Control, publish func(runner.Snapshot)) error {
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	handler, err := NewHandler(m)
	if err != nil {
		t.Fatal(err)
	}
	var state State
	res := apiRequest(t, handler, http.MethodGet, "/api/state", "", nil)
	if err = json.Unmarshal(res.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	settings, _ := m.Settings()
	emptyBody := map[string]any{"revision": settings.Revision, "max_per_side": 10, "day": "NK225_D07", "night": "NK225_D07", "windows": []config.MethodWindow{}}
	res = apiRequest(t, handler, http.MethodPut, "/api/products/NK225mini/settings", state.CSRFToken, emptyBody)
	if res.Code != http.StatusBadRequest {
		t.Fatal("明示空配列が旧昼夜運転へ戻りました", res.Code, res.Body.String())
	}
	// 全般RESTはomitemptyを経由しない実際のJSON空配列を送る。
	rawSettings, _ := json.Marshal(settings)
	var globalBody map[string]any
	if err = json.Unmarshal(rawSettings, &globalBody); err != nil {
		t.Fatal(err)
	}
	globalBody["instruments"].([]any)[1].(map[string]any)["windows"] = []any{}
	res = apiRequest(t, handler, http.MethodPut, "/api/settings", state.CSRFToken, globalBody)
	if res.Code != http.StatusConflict {
		t.Fatal("全般RESTの明示空配列を許可しました", res.Code, res.Body.String())
	}
	windows := []config.MethodWindow{{ID: "day", Session: "Day", Start: "SESSION_START", End: "SESSION_END", Method: "NK225_D07"}, {ID: "early", Session: "Night", Start: "SESSION_START", End: "US_OPEN-00:15", Method: "NK225_D07"}, {ID: "late", Session: "Night", Start: "US_OPEN+00:15", End: "SESSION_END", Method: "NK225_PG04"}}
	body := map[string]any{"revision": settings.Revision, "max_per_side": 10, "day": "NK225_D07", "night": "NK225_D07", "windows": windows}
	res = apiRequest(t, handler, http.MethodPut, "/api/products/NK225mini/settings", state.CSRFToken, body)
	if res.Code != http.StatusOK {
		t.Fatal(res.Code, res.Body.String())
	}
	settings, _ = m.Settings()
	if len(settings.Instruments[1].Windows) != 3 {
		t.Fatal("時間帯が保存されません")
	}
	settings.Instruments[1].Windows[0].Method = "NK225_PG04"
	unchanged, _ := m.Settings()
	if unchanged.Instruments[1].Windows[0].Method != "NK225_D07" {
		t.Fatal("REST用コピーが元設定を変更しました")
	}
	delete(body, "windows")
	body["revision"] = unchanged.Revision
	res = apiRequest(t, handler, http.MethodPut, "/api/products/NK225mini/settings", state.CSRFToken, body)
	if res.Code != http.StatusConflict {
		t.Fatal("旧画面が明示枠を消しました", res.Code)
	}
	body["windows"] = windows
	if err = m.SetMode("NK225mini", "dryrun", unchanged.Revision, "試験"); err != nil {
		t.Fatal(err)
	}
	current, _ := m.Settings()
	body["revision"] = current.Revision
	res = apiRequest(t, handler, http.MethodPut, "/api/products/NK225mini/settings", state.CSRFToken, body)
	if res.Code != http.StatusConflict {
		t.Fatal("稼働中に時間帯を変更できました", res.Code)
	}
}
