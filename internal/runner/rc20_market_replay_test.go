package runner

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
)

// readRCMarketCSV は正本や確定足のCSVを列名で読み込みます。
//
// 引数: t(*testing.T)、path(string)はファイル名。返り値: []map[string]stringは原始行順の列値。
func readRCMarketCSV(t *testing.T, path string) []map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) == 0 {
		t.Fatalf("%s のCSVが不正 %v", path, err)
	}
	var result []map[string]string
	for _, record := range rows[1:] {
		r := map[string]string{}
		for i, v := range record {
			r[strings.TrimPrefix(rows[0][i], "\ufeff")] = v
		}
		result = append(result, r)
	}
	return result
}

// rcMarketDecimal は照合する数値の欠落・解釈違いを検出します。
//
// 引数: t(*testing.T)、s(string)は研究CSVの値。返り値: float64は数値。
func rcMarketDecimal(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// replayRCMarket は共有ラージの時系列から実装の入口判定、単一口座、約定までを再生します。
//
// 引数: t(*testing.T)、market/day(string)は原板親と場名、tradesは正式CSV行、summaryは正式日別行。
// 返り値: なし。約定時計・原行・売買方向・幅・価格・費用後の収支と日別内訳を照合します。
func replayRCMarket(t *testing.T, market, day string, trades []map[string]string, summary map[string]string) {
	t.Helper()
	start, end, ok := rcSessionTimes(day)
	if !ok {
		t.Fatal(day)
	}
	plan := schedule.Plan{ID: day, Kind: "Day", Start: start, End: end, ForceClose: end.Add(-15 * time.Minute)}
	session := strategy.Session{ID: day, Kind: "Day", Start: seconds(start), End: seconds(end), ForceClose: seconds(plan.ForceClose)}
	params, err := strategy.ParametersForMethod("NK225", "Day", "RC20")
	if err != nil {
		t.Fatal(err)
	}
	features, err := strategy.NewFeatures(session, map[string]float64{"NK225": 10, "TOPIX": 0.5}, params.Features)
	if err != nil {
		t.Fatal(err)
	}
	account, err := strategy.New(strategy.Config{Reference: "NK225", Product: "NK225mini", Cap: 1, CoreQuantity: 1, ExtraMaxQuantity: 1, LargeTick: 10, PointValue: 100, Parameters: params}, session)
	if err != nil {
		t.Fatal(err)
	}
	// ----------------------------------------
	// 限月と5分足は前史収集器と同じパーサで取り、過去数値種を配布用データから立ち上げる。
	current, err := rcExternalSession(market, day, start, end)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	features.RCEntry, err = prepareRCEntry(cfg, plan, current.Contract)
	if err != nil {
		t.Fatal(err)
	}
	features.RCOnly = true
	snapshot := controller.Snapshot{SessionID: day, Session: controller.Session{StartsAt: start, EndsAt: end}, AsOf: end}
	rcCandleBatch(features.RCEntry, 5, controller.Candles{Snapshot: snapshot, Data: current.Bars}, end, true)
	var one []controller.Candle
	for _, r := range readRCMarketCSV(t, filepath.Join(market, day, "candle_1min.csv")) {
		if r["closed"] != "true" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, r["time"])
		if err != nil {
			t.Fatal(err)
		}
		one = append(one, controller.Candle{Time: at, Open: rcMarketDecimal(t, r["open"]), High: rcMarketDecimal(t, r["high"]), Low: rcMarketDecimal(t, r["low"]), Close: rcMarketDecimal(t, r["close"]), Volume: rcMarketDecimal(t, r["volume"]), VolumeComplete: r["volume_complete"] == "true", Closed: true})
	}
	rcCandleBatch(features.RCEntry, 1, controller.Candles{Snapshot: snapshot, Data: one}, end, true)
	// ----------------------------------------
	// 全原行を順番どおり読み込み、シグナルを注入せず、約定価格は各行の清算側BBOを使用する。
	book, err := os.Open(filepath.Join(market, day, "book.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	gz, err := gzip.NewReader(book)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	scanner := bufio.NewScanner(gz)
	filled, line := 0, 0
	var previous, entry, profit, loss float64
	var direction int
	for scanner.Scan() {
		line++
		var b struct {
			CurrentPriceTime, Symbol string
			CurrentPrice             float64
			Buy1, Sell1              struct{ Price float64 }
		}
		if err = json.Unmarshal(scanner.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		clock, err := time.Parse(time.RFC3339Nano, b.CurrentPriceTime)
		if err != nil || clock.Before(start) || clock.After(end) || b.CurrentPrice <= 0 {
			continue
		}
		at := seconds(clock)
		if at < previous {
			continue
		}
		previous = at
		if b.Symbol != current.Contract {
			t.Fatalf("%s 原行%d のラージ限月が変更", day, line)
		}
		o, err := features.OnBoard(strategy.Board{Reference: "NK225", Time: at, Received: at, Last: b.CurrentPrice, Bid: b.Buy1.Price, Ask: b.Sell1.Price})
		if err != nil {
			t.Fatal(err)
		}
		orders, err := account.Observe(o, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range orders {
			if filled >= len(trades) {
				t.Fatalf("%s 原行%d 余分な注文 %+v", day, line, s)
			}
			r := trades[filled]
			sign := 1
			if r["方向"] == "売り" {
				sign = -1
			}
			price := o.Ask
			if s.Side < 0 {
				price = o.Bid
			}
			jst := clock.In(start.Location()).Format("2006-01-02 15:04:05")
			fill := strategy.Fill{SignalID: s.ID, ExecutionID: s.ID + "-照合", Quantity: 1, Price: price, Time: s.Time, Fee: 38.5}
			if s.Action == "new" {
				var evidence struct{ Reservation struct{ At float64 } }
				if err = json.Unmarshal(s.Evidence, &evidence); err != nil {
					t.Fatal(err)
				}
				q0 := time.Unix(int64(evidence.Reservation.At), 0).In(start.Location()).Format("2006-01-02 15:04:05")
				if direction != 0 || s.Side != sign || q0 != r["判断日時JST"] || jst != r["新規日時JST"] || price != rcMarketDecimal(t, r["建値pt"]) || s.Risk != rcMarketDecimal(t, r["IFD片幅pt"]) || strconv.Itoa(line) != r["新規原行"] {
					t.Fatalf("%s #%d 新規 方向%d 判断%s 新規%s %.0f 原行%d 幅%.0f 正本%v", day, filled+1, s.Side, q0, jst, price, line, s.Risk, r)
				}
				entry, direction = price, s.Side
				fill.HoldID = s.ID + "-建玉"
			} else {
				if direction == 0 {
					t.Fatalf("%s 原行%d 建玉がない返済", day, line)
				}
				net := float64(direction)*(price-entry)*100 - 1077
				if s.Side != -sign || jst != r["決済日時JST"] || price != rcMarketDecimal(t, r["決済値pt"]) || strconv.Itoa(line) != r["決済原行"] || net != rcMarketDecimal(t, r["費用後収支円"]) {
					t.Fatalf("%s #%d 返済 方向%d %s %.0f 原行%d 収支%.0f 正本%v", day, filled+1, s.Side, jst, price, line, net, r)
				}
				if net >= 0 {
					profit += net
				} else {
					loss -= net
				}
				fill.Closed = s.Targets
				direction = 0
				filled++
			}
			if err = account.OnFill(fill); err != nil {
				t.Fatal(err)
			}
			if err = account.OnOrderDone(s.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if direction != 0 || filled != len(trades) || filled != int(rcMarketDecimal(t, summary["建玉回数"])) || profit != rcMarketDecimal(t, summary["既知利益円"]) || loss != rcMarketDecimal(t, summary["既知損失円"]) || profit-loss != rcMarketDecimal(t, summary["確定収支円"]) {
		t.Fatalf("%s 取得%d 利益%.0f 損失%.0f 正本%v", day, filled, profit, loss, summary)
	}
}

// TestRC20MarketReplay は共有の市場原板から45デイの公式研究CSVまでを通しで照合します。
//
// 引数: t(*testing.T)。RC20_RESEARCH_ROOTは研究リポジトリ、RC20_MARKET_ROOTは任意の日経原板親。
// 返り値: なし。外部の研究資料が指定されない環境では独立して実行可能な通常テストに委ねます。
func TestRC20MarketReplay(t *testing.T) {
	research := os.Getenv("RC20_RESEARCH_ROOT")
	if research == "" {
		t.Skip("原板・研究正本のある環境でRC20_RESEARCH_ROOTを指定")
	}
	market := os.Getenv("RC20_MARKET_ROOT")
	if market == "" {
		market = filepath.Join(filepath.Dir(research), "JP_OSE_Data", "future", "NK225")
	}
	folders, err := filepath.Glob(filepath.Join(research, "outputs", "00228_*", "228_E0RC20_*"))
	if err != nil || len(folders) != 1 {
		t.Fatalf("試行228の基準候補が一意に見つかりません %v", err)
	}
	days := readRCMarketCSV(t, filepath.Join(folders[0], "デイ.csv"))
	trades := readRCMarketCSV(t, filepath.Join(folders[0], "建玉明細.csv"))
	byDay := map[string][]map[string]string{}
	for _, r := range trades {
		byDay[r["セッション"]] = append(byDay[r["セッション"]], r)
	}
	if len(days) != 45 || len(trades) != 133 {
		t.Fatalf("正本件数 %d日 %d建玉", len(days), len(trades))
	}
	for _, r := range days {
		day := r["セッション"]
		t.Run(day, func(t *testing.T) { t.Parallel(); replayRCMarket(t, market, day, byDay[day], r) })
	}
}
