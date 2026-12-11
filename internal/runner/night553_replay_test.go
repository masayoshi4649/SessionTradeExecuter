package runner

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
)

// nightReplayReader は一つの原板ファイルを物理行の順に一行だけ先読みします。
type nightReplayReader struct {
	scan  *bufio.Scanner
	board controller.Board
	at    time.Time
	line  int64
}

// nightReplayBook は両指数を同時に流すため、圧縮版優先で逐次読み込みを用意します。
//
// 引数は試験 t (*testing.T)、原板のフォルダ directory (string)。返り値は読取器 (*nightReplayReader)。
func nightReplayBook(t *testing.T, directory string) *nightReplayReader {
	t.Helper()
	f, err := os.Open(filepath.Join(directory, "book.jsonl.gz"))
	compressed := err == nil
	if os.IsNotExist(err) {
		f, err = os.Open(filepath.Join(directory, "book.jsonl"))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	var input io.Reader = f
	if compressed {
		z, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { z.Close() })
		input = z
	}
	r := &nightReplayReader{scan: bufio.NewScanner(input)}
	r.advance(t)
	return r
}

// advance は価格時刻のある次の物理行を読み、末尾では時刻をゼロにします。
//
// 引数は試験 t (*testing.T)。返り値はありません。
func (r *nightReplayReader) advance(t *testing.T) {
	for r.scan.Scan() {
		r.line++
		if err := json.Unmarshal(r.scan.Bytes(), &r.board); err != nil {
			t.Fatal(err)
		}
		if at, err := time.Parse(time.RFC3339Nano, r.board.CurrentPriceTime); err == nil {
			r.at = at
			return
		}
	}
	if err := r.scan.Err(); err != nil {
		t.Fatal(err)
	}
	r.at = time.Time{}
}

// nightReplayCandles は足を閉じた時刻ごとの入力に分けて先読みを避けます。
//
// 引数は試験 t (*testing.T)、原板の親 market、場名 id (string)、立会 start/end (time.Time)。
// 返り値は足を市場別・足幅別に持つ確定秒の索引 (map[int64]candleBundle) です。
func nightReplayCandles(t *testing.T, market, id string, start, end time.Time) map[int64]candleBundle {
	t.Helper()
	ready := map[int64]candleBundle{}
	for _, ref := range []string{"NK225", "TOPIX"} {
		for _, width := range []int{1, 5} {
			for _, row := range readRCMarketCSV(t, filepath.Join(market, ref, id, fmt.Sprintf("candle_%dmin.csv", width))) {
				at, err := time.Parse(time.RFC3339Nano, row["time"])
				if err != nil {
					t.Fatal(err)
				}
				finish := at.Add(time.Duration(width) * time.Minute)
				group := ready[finish.Unix()]
				if group.One == nil {
					group.One = map[string]controller.Candles{}
					group.Five = map[string]controller.Candles{}
				}
				slot := group.One
				if width == 5 {
					slot = group.Five
				}
				slot[ref] = controller.Candles{Snapshot: controller.Snapshot{SessionID: id, Session: controller.Session{StartsAt: start, EndsAt: end}, AsOf: finish}, Data: []controller.Candle{{Time: at, Open: rcMarketDecimal(t, row["open"]), High: rcMarketDecimal(t, row["high"]), Low: rcMarketDecimal(t, row["low"]), Close: rcMarketDecimal(t, row["close"]), Volume: rcMarketDecimal(t, row["volume"]), VolumeComplete: row["volume_complete"] == "true", Closed: row["closed"] == "true"}}}
				ready[finish.Unix()] = group
			}
		}
	}
	return ready
}

type nightReplayTrade struct {
	Signal, Entry, Exit, Reason string
	EntryPrice, ExitPrice       float64
}

// TestNight553ResearchReplay は研究553の全通知と共同一枚口座の取得・返済を原板から比較します。
//
// 引数は試験 t (*testing.T)。NIGHT553_RESEARCH_ROOT は研究リポジトリ、NIGHT553_MARKET_ROOT は任意の future フォルダです。
// NIGHT553_REPLAY_SESSIONS は全場なら all、個別なら場名のカンマ区切り。NIGHT553_HISTORY_ROOT で同梱分に外部の日経前史を加えられます。
// 返り値なし。既定の二夜は522による元壁例外と524による米後通常の実取得を一夜ずつ含みます。
func TestNight553ResearchReplay(t *testing.T) {
	root := os.Getenv("NIGHT553_RESEARCH_ROOT")
	if root == "" {
		t.Skip("NIGHT553_RESEARCH_ROOT指定時に研究553の原板と照合")
	}
	market := os.Getenv("NIGHT553_MARKET_ROOT")
	if market == "" {
		market = filepath.Join(filepath.Dir(root), "JP_OSE_Data", "future")
	}
	directories, err := filepath.Glob(filepath.Join(root, "outputs", "00553_*", "厳格522と米後524"))
	if err != nil || len(directories) != 1 {
		t.Fatalf("553の正本フォルダ %v %v", directories, err)
	}
	source := directories[0]
	sessions := []string{"2026-09-30_Night", "2026-10-01_Night"}
	if selected := os.Getenv("NIGHT553_REPLAY_SESSIONS"); selected == "all" {
		sessions = nil
		for _, row := range readRCMarketCSV(t, filepath.Join(source, "全セッション.csv")) {
			sessions = append(sessions, row["セッション"])
		}
	} else if selected != "" {
		sessions = strings.Split(selected, ",")
	}
	notices := readRCMarketCSV(t, filepath.Join(source, "全通知の採否.csv"))
	trades := readRCMarketCSV(t, filepath.Join(source, "建玉と含み損益OHLC.csv"))
	for _, id := range sessions {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			replayNight553Market(t, market, id, notices, trades)
		})
	}
}

// replayNight553Market は二つの原板と当時確定した足を本体へ逐次渡し、研究の気配約定規約で全口座を検査します。
//
// 引数は t (*testing.T)、原板親と場名 market/id (string)、正本の notices/trades ([]map[string]string)。返り値なし。
func replayNight553Market(t *testing.T, market, id string, notices, trades []map[string]string) {
	t.Helper()
	start, end, ok := rcSessionTimes(id)
	if !ok {
		t.Fatal(id)
	}
	cfg := config.Defaults()
	cfg.Root = t.TempDir()
	cfg.Runtime.RC20HistoryDirectory = os.Getenv("NIGHT553_HISTORY_ROOT")
	plan, err := schedule.Build(id, start, end, cfg.Schedule)
	if err != nil {
		t.Fatal(err)
	}
	readers := map[string]*nightReplayReader{}
	for _, ref := range []string{"NK225", "TOPIX"} {
		readers[ref] = nightReplayBook(t, filepath.Join(market, ref, id))
	}
	stream, err := newNightStream(cfg, plan, readers["NK225"].board.Symbol)
	if err != nil {
		t.Fatal(err)
	}
	ready := nightReplayCandles(t, market, id, start, end)
	policy := night553.NewPolicy(start, stream.open)
	var gotNotices, wantNotices []string
	var gotTrades, wantTrades []nightReplayTrade
	const layout = "2006-01-02 15:04:05-07:00"
	key := func(clock, symbol, source, side string) string {
		return strings.Join([]string{clock, symbol, source, side}, " ")
	}
	sigKey := func(s night553.Signal) string {
		sym := "日経"
		if s.Product == night553.TOPIX {
			sym = "TOPIX"
		}
		return key(s.At.In(start.Location()).Format(layout), sym, s.Source, fmt.Sprint(s.Side))
	}
	// ----------------------------------------
	for _, row := range notices {
		if row["セッション"] == id {
			wantNotices = append(wantNotices, key(row["通知"], row["商品"], row["入口"], row["方向"]))
		}
	}
	for _, row := range trades {
		if row["セッション"] != id {
			continue
		}
		side := "1"
		if row["売買"] == "売" {
			side = "-1"
		}
		tr := nightReplayTrade{Signal: key(row["通知"], row["商品"], row["入口"], side), Entry: row["取得"], EntryPrice: rcMarketDecimal(t, row["建値気配"]), Exit: row["返済"], Reason: row["返済理由"]}
		if tr.Exit != "" {
			tr.ExitPrice = rcMarketDecimal(t, row["返済気配"])
		}
		wantTrades = append(wantTrades, tr)
	}
	// ----------------------------------------
	apply := func(at time.Time, quotes []night553.Quote, all, preAcquired, extra []night553.Signal, _ int64) error {
		previouslyHalted := policy.Halted
		for _, q := range quotes {
			policy.OnQuote(q)
			if policy.Halted {
				continue
			}
			if p := policy.Pending; p != nil && q.Product == p.Product && at.After(p.At) && !at.After(p.At.Add(30*time.Second)) {
				price := q.Ask
				if p.Side < 0 {
					price = q.Bid
				}
				gotTrades = append(gotTrades, nightReplayTrade{Signal: sigKey(*p), Entry: at.Format(layout), EntryPrice: price, Reason: "未知"})
				policy.OnEntryFill(at, price)
			}
			if p := policy.Holding; p != nil && p.Product == q.Product && !policy.TriggeredAt.IsZero() && at.After(policy.TriggeredAt) {
				price := q.Bid
				if p.Side < 0 {
					price = q.Ask
				}
				index := len(gotTrades) - 1
				gotTrades[index].Exit, gotTrades[index].ExitPrice, gotTrades[index].Reason = at.Format(layout), price, policy.ExitReason
				policy.OnExitFill(at, price)
			}
		}
		policy.OnClock(at)
		if !previouslyHalted && policy.Halted {
			t.Logf("%s 観測打切り %s 最終気配=%v 発動=%v", at, policy.ExitReason, policy.LastQuote, policy.TriggeredAt)
		}
		if p := policy.Pending; p != nil && !at.Before(p.At.Add(30*time.Second)) {
			policy.OnEntryCancel(at)
		}
		base := all
		if !policy.PostEligible() {
			base = preAcquired
		}
		for _, s := range base {
			if !s.Vetoed {
				gotNotices = append(gotNotices, sigKey(s))
			}
		}
		if len(base) == 0 {
			for _, s := range extra {
				gotNotices = append(gotNotices, sigKey(s))
			}
		}
		policy.Select(at, base, extra)
		return nil
	}
	// ----------------------------------------
	for at := start; at.Before(end); at = at.Add(time.Second) {
		if group, ok := ready[at.Unix()]; ok {
			stream.candles(group, at, true)
		}
		for _, ref := range []string{"NK225", "TOPIX"} {
			cursor := readers[ref]
			for !cursor.at.IsZero() && cursor.at.Unix() <= at.Unix() {
				if err := stream.book(ref, cursor.board, cursor.at, cursor.line); err != nil {
					t.Fatal(err)
				}
				cursor.advance(t)
			}
		}
		if err := stream.drain(at, apply); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(gotNotices)
	slices.Sort(wantNotices)
	if !slices.Equal(gotNotices, wantNotices) {
		t.Errorf("通知 実装%d %v\n研究%d %v", len(gotNotices), gotNotices, len(wantNotices), wantNotices)
	}
	if !slices.Equal(gotTrades, wantTrades) {
		t.Errorf("建玉 実装%d %v\n研究%d %v", len(gotTrades), gotTrades, len(wantTrades), wantTrades)
	}
	t.Logf("全通知%d件・取得%d件", len(gotNotices), len(gotTrades))
}

// TestNight553SameSecondExit は同じ秒の二行目で固定利確に達した場合も口座へ届けることを検査します。
//
// 引数は試験 t (*testing.T)。返り値なし。先頭行だけを残すと、過去の実板では返済期限切れまで生じました。
func TestNight553SameSecondExit(t *testing.T) {
	start, _, _ := rcSessionTimes("2026-09-30_Night")
	at := start.Add(time.Hour)
	stream := nightStream{base: night553.NewBase(start, time.Time{}), addon: night553.NewAddon(start, time.Time{}), start: start,
		next: at.Unix(), end: at.Add(time.Second).Unix(), rows: map[int64][]nightInput{}, symbols: map[string]string{}}
	p := night553.NewPolicy(start, time.Time{})
	signal := night553.Signal{At: at.Add(-time.Minute), Product: night553.TOPIX, Side: -1, Source: "米前逆張り"}
	if _, ok := p.Select(signal.At, []night553.Signal{signal}, nil); !ok {
		t.Fatal("検査用の売りを予約できません")
	}
	p.OnEntryFill(signal.At.Add(time.Second), 4100)
	for i, ask := range []float64{4085.5, 4085} {
		board := controller.Board{CurrentPrice: 4085, Buy1: controller.Level{Price: ask - .5}, Sell1: controller.Level{Price: ask}}
		if err := stream.book("TOPIX", board, at, int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.drain(at, func(_ time.Time, quotes []night553.Quote, _, _, _ []night553.Signal, _ int64) error {
		for _, q := range quotes {
			p.OnQuote(q)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if p.ExitReason != "固定利確" || !p.TriggeredAt.Equal(at) {
		t.Fatalf("同秒二行目の15pt利確を見逃しています: %+v", p)
	}
}
