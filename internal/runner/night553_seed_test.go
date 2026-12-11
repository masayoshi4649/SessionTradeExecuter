package runner

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
)

// TestRegenerateNight553Seed は明示した完了場まで、共通種に続く確定5分足を収集します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。両方の環境変数の指定時だけ書き出します。
func TestRegenerateNight553Seed(t *testing.T) {
	source, through := os.Getenv("NIGHT553_SEED_SOURCE"), os.Getenv("NIGHT553_SEED_THROUGH")
	if source == "" && through == "" {
		t.Skip("専用種を手動更新する場合だけ実行")
	}
	_, limit, ok := rcSessionTimes(through)
	if source == "" || !ok || limit.After(time.Now()) {
		t.Fatal("日経原データと、既に終了した最終場を指定してください")
	}
	common, err := rcSeedSessions()
	if err != nil {
		t.Fatal(err)
	}
	last := common[len(common)-1].End
	items, err := os.ReadDir(source)
	if err != nil {
		t.Fatal(err)
	}
	var collected []rcSessionBars
	total := 0
	for _, item := range items {
		id := item.Name()
		start, end, ok := rcSessionTimes(id)
		if !item.IsDir() || !ok || !end.After(last) || end.After(limit) {
			continue
		}
		fromCSV, err := rcExternalSession(source, id, start, end)
		if err != nil {
			t.Fatal(err)
		}
		s, err := mergeRCBars(rcSessionBars{}, fromCSV, end)
		if err != nil || len(s.Bars) == 0 || len(s.Bars) != len(fromCSV.Bars) {
			t.Fatalf("%sの確定足・時間格子に不整合: %v", id, err)
		}
		collected = append(collected, s)
		total += len(s.Bars)
	}
	if len(collected) == 0 || collected[len(collected)-1].Session != through {
		t.Fatal("最終場に確定足がありません")
	}
	// ----------------------------------------
	var output bytes.Buffer
	z, err := gzip.NewWriterLevel(&output, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(z).Encode(collected); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("night553_seed.json.gz", output.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s〜%sの%d場・%d本、%dバイト", collected[0].Session, through, len(collected), total, output.Len())
}

// TestNight553Seed は追加種の重複・順序と、当場・異限月を起動時に混ぜないことを検査します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。
func TestNight553Seed(t *testing.T) {
	common, err := rcSeedSessions()
	if err != nil {
		t.Fatal(err)
	}
	both, err := rcSeedSessions(night553Seed)
	if err != nil {
		t.Fatal(err)
	}
	added := both[len(common):]
	if len(added) == 0 {
		t.Fatal("553用の追加前史がありません")
	}
	last := common[len(common)-1].End
	for _, s := range added {
		if s.Start.Before(last) || len(s.Bars) == 0 || s.Contract == "" {
			t.Fatalf("前史の境界が不正: %s", s.Session)
		}
		last = s.End
	}
	// ----------------------------------------
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	first := added[0]
	plan := schedule.Plan{Start: first.Start, End: first.End, ID: first.Session}
	for _, prior := range []struct {
		plan     schedule.Plan
		contract string
	}{
		{plan, first.Contract},
		{schedule.Plan{Start: last.Add(time.Hour), End: last.Add(14 * time.Hour), ID: "後続の夜"}, "別の限月"},
	} {
		before, e := prepareRCEntry(cfg, prior.plan, prior.contract)
		if e != nil {
			t.Fatal(e)
		}
		after, e := prepareRCEntry(cfg, prior.plan, prior.contract, night553Seed)
		if e != nil {
			t.Fatal(e)
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatal("開始前に使えないデータが反映されました")
		}
	}
}

// TestNight553SeedAgainstExternal は同梱のみの指標状態を全原本からの暖機と照合します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。原本の場所はNIGHT553_RESEARCH_ROOTで指定します。
func TestNight553SeedAgainstExternal(t *testing.T) {
	root := os.Getenv("NIGHT553_RESEARCH_ROOT")
	if root == "" {
		t.Skip("共有の日経ラージ原本を指定したときに実行")
	}
	common, err := rcSeedSessions()
	if err != nil {
		t.Fatal(err)
	}
	all, err := rcSeedSessions(night553Seed)
	if err != nil {
		t.Fatal(err)
	}
	added := all[len(common):]
	dir := filepath.Join(filepath.Dir(root), "JP_OSE_Data", "future", "NK225")
	for _, s := range added {
		raw, err := rcExternalSession(dir, s.Session, s.Start, s.End)
		if err != nil {
			t.Fatal(err)
		}
		if raw.Contract != s.Contract || !reflect.DeepEqual(s.Bars, raw.Bars) {
			t.Fatalf("原本と異なる5分足 %s", s.Session)
		}
	}
	// ----------------------------------------
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	externalCfg := cfg
	externalCfg.Runtime.RC20HistoryDirectory = dir
	for _, s := range added {
		if !strings.HasSuffix(s.Session, "_Day") {
			continue
		}
		id := strings.TrimSuffix(s.Session, "_Day") + "_Night"
		start, end, _ := rcSessionTimes(id)
		plan := schedule.Plan{Start: start, End: end, ID: id}
		embedded, err := prepareRCEntry(cfg, plan, s.Contract, night553Seed)
		if err != nil {
			t.Fatal(err)
		}
		external, err := prepareRCEntry(externalCfg, plan, s.Contract)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(embedded, external) {
			t.Fatalf("%sの指標状態が原本からの全前史と一致しません", id)
		}
	}
}
