package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
)

// TestRC20WarmupWithoutTOPIX は日経だけの立会情報から専用入口を起動し、他手法併用の要件も照合します。
//
// 引数: t（*testing.T）は試験です。返り値: なし。
func TestRC20WarmupWithoutTOPIX(t *testing.T) {
	cfg, bundle, histories, start, cutoff := bootstrapFixture(t)
	cfg.Root = t.TempDir()
	cfg.Algorithm = nil
	cfg.Windows = []config.MethodWindow{{ID: "Day", Session: "Day", Start: "SESSION_START", End: "SESSION_END", Method: "NK225_RC20_POINTS"}}
	delete(bundle.One, "TOPIX")
	delete(bundle.Five, "TOPIX")
	delete(histories, "TOPIX")
	for _, product := range []string{"NK225", "NK225mini", "NK225micro"} {
		t.Run(product, func(t *testing.T) {
			cfg.Markets = map[string]config.Market{"NK225": {Enabled: true, Product: product, MaxPerSide: 1, CoreQuantity: 1, ExtraQuantity: 1}}
			a := app{cfg: cfg, bundle: bundle, view: controller.OrdersView{Session: &controller.Session{StartsAt: start}},
				registrations: map[string]controller.Future{product: {Symbol: product}, "NK225": {Symbol: "日経ラージ"}}}
			if !a.needsPrepare() {
				t.Fatal("日経単独で履歴準備を開始できません")
			}
			store, _, _ := bootstrapStore(t)
			ready, err := prepareHistory(context.Background(), cfg, bundle, histories, store, cutoff, cutoff, "日経ラージ")
			if err != nil {
				t.Fatal(err)
			}
			if !ready.Features.RCOnly || ready.Features.RCEntry == nil || ready.Features.RCContract != "日経ラージ" ||
				ready.Generation != bundle.One["NK225"].Snapshot.Generation || len(ready.Rows) != 0 {
				t.Fatal("登録限月と日経の世代だけを使う履歴暖機が不正です")
			}
			// ----------------------------------------
			a.cfg.Windows = append(a.cfg.Windows, config.MethodWindow{ID: "Night", Session: "Night", Start: "SESSION_START", End: "SESSION_END", Method: "NK225_P164_06"})
			if a.needsPrepare() || len(feedReferences(a.cfg)) != 2 || !rcOnly(a.cfg, "Day") {
				t.Fatal("他手法の併用時に必要な二市場の登録又は日中の指標選択が不正です")
			}
		})
	}
}

// TestRC20ConcurrentHistoryCache は同じ場を観測する複数商品からの部分履歴が全て残ることを確認します。
//
// 引数: t(*testing.T)は試験の報告先です。
// 返り値: なし。全書込みの成功と各時刻の足を検査します。
func TestRC20ConcurrentHistoryCache(t *testing.T) {
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	id := "2026-11-23_Day"
	start, end, _ := rcSessionTimes(id)
	ready := make(chan struct{})
	done := make(chan error, 3)
	for i := range 3 {
		at := start.Add(time.Duration(i) * 5 * time.Minute)
		go func() {
			<-ready
			done <- saveRCBars(cfg, rcSessionBars{Session: id, Contract: "日経ラージ", Start: start, End: end,
				Bars: []controller.Candle{{Time: at, Closed: true}}}, end)
		}()
	}
	close(ready)
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}

	// ----------------------------------------
	data, err := os.ReadFile(cfg.Path(filepath.Join(cfg.Runtime.DataDirectory, "確定足", "NK225", id+".json")))
	if err != nil {
		t.Fatal(err)
	}
	var saved rcSessionBars
	if err = json.Unmarshal(data, &saved); err != nil || len(saved.Bars) != 3 {
		t.Fatal("保存した3本の足を読み取れません", saved.Bars, err)
	}
	for i, bar := range saved.Bars {
		if !bar.Time.Equal(start.Add(time.Duration(i) * 5 * time.Minute)) {
			t.Fatal("確定足の時刻が一致しません", bar.Time)
		}
	}
}

// TestRC20HistoryCache は再接続時の部分履歴を併合し、未確定足と異限月を分離します。
//
// 引数: t（*testing.T）は試験です。返り値: なし。
func TestRC20HistoryCache(t *testing.T) {
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	id := "2026-11-23_Day"
	start, end, ok := rcSessionTimes(id)
	if !ok {
		t.Fatal("場名が不正です")
	}
	candle := func(minutes int, closed bool) controller.Candle {
		return controller.Candle{Time: start.Add(time.Duration(minutes) * time.Minute), Close: 51000, Closed: closed}
	}
	s := rcSessionBars{Session: id, Contract: "日経ラージ同限月", Start: start, End: end,
		Bars: []controller.Candle{candle(5, true), candle(10, true), candle(15, false)}}
	if err := saveRCBars(cfg, s, start.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.Bars = []controller.Candle{candle(0, true), candle(5, true), candle(15, true), candle(1, true)}
	if err := saveRCBars(cfg, s, start.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// ----------------------------------------
	path := cfg.Path(filepath.Join(cfg.Runtime.DataDirectory, "確定足", "NK225", id+".json"))
	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved rcSessionBars
	if err = json.Unmarshal(bytes, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Bars) != 3 || !saved.Bars[0].Time.Equal(start) || !saved.Bars[1].Time.Equal(start.Add(5*time.Minute)) ||
		!saved.Bars[2].Time.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("公表済み3本の時間順保存が不正です: %+v", saved.Bars)
	}
	s.Contract = "日経ラージ別限月"
	if err = saveRCBars(cfg, s, end); err == nil {
		t.Fatal("同一場の限月混在を受理しました")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(bytes) {
		t.Fatal("異限月の書込で正本が変わりました")
	}
}
