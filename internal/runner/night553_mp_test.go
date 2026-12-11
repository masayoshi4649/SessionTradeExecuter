package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
)

// TestNight553BaseMarketParity は438の9商品枝を実板から再生し、米後379許可だけを口座正本から与えて照合します。
//
// 引数はt（*testing.T）。返り値なし。NIGHT553_RESEARCH_ROOTは研究リポジトリのパスです。
func TestNight553BaseMarketParity(t *testing.T) {
	root := os.Getenv("NIGHT553_RESEARCH_ROOT")
	if root == "" {
		t.Skip("共有の原板と438の研究正本を指定したときに実行")
	}
	ref, err := filepath.Glob(filepath.Join(root, "outputs", "00624_*", "一枚の全口座", "438_元", "全通知の採否.csv"))
	if err != nil || len(ref) != 1 {
		t.Fatalf("438の研究元帳 %v %v", ref, err)
	}
	events := map[string][]string{}
	for _, r := range readRCMarketCSV(t, ref[0]) {
		product := r["商品"]
		if product == "日経" {
			product = "NK225"
		}
		events[r["セッション"]] = append(events[r["セッション"]], strings.Join([]string{r["通知"], product, r["入口"], r["方向"]}, "/"))
	}
	market := filepath.Join(filepath.Dir(root), "JP_OSE_Data", "future")
	for _, r := range readRCMarketCSV(t, filepath.Join(filepath.Dir(ref[0]), "全セッション.csv")) {
		day := r["セッション"]
		t.Run(day, func(t *testing.T) {
			t.Parallel()
			start, end, ok := rcSessionTimes(day)
			if !ok {
				t.Fatal(day)
			}
			us := nightUSOpen(start)
			cfg := config.Config{}
			cfg.Runtime.RC20HistoryDirectory = filepath.Join(market, "NK225")
			readers := map[night553.Instrument]*nightReplayReader{}
			for _, product := range []night553.Instrument{night553.NK225, night553.TOPIX} {
				readers[product] = nightReplayBook(t, filepath.Join(market, string(product), day))
			}
			stream, err := newNightStream(cfg, schedule.Plan{ID: day, Kind: "Night", Start: start, End: end, USOpen: us}, readers[night553.NK225].board.Symbol)
			if err != nil {
				t.Fatal(err)
			}
			bars := nightReplayCandles(t, market, day, start, end)
			// ----------------------------------------
			var actual []string
			postEligible := r["米後のTOPIXを許可"] == "1"
			for at := start; at.Before(end.Add(-16 * time.Minute)); at = at.Add(time.Second) {
				if packet, ok := bars[at.Unix()]; ok {
					stream.candles(packet, at, true)
				}
				for product, rd := range readers {
					for !rd.at.IsZero() && rd.at.Unix() <= at.Unix() {
						board := rd.board
						if product == night553.NK225 {
							if err := stream.mp.observe(board, stream.base); err != nil {
								t.Fatal(err)
							}
						}
						stream.base.ObserveBook(night553.Quote{Product: product, At: rd.at, Bid: board.Buy1.Price, Ask: board.Sell1.Price}, board)
						if product == night553.TOPIX && (us.IsZero() || at.After(us.Add(30*time.Second))) {
							delete(readers, product)
							break
						}
						rd.advance(t)
					}
				}
				for _, s := range stream.base.SignalsAt(at, postEligible) {
					if !s.Vetoed {
						actual = append(actual, fmt.Sprintf("%s/%s/%s/%d", at.Format("2006-01-02 15:04:05Z07:00"), s.Product, s.Source, s.Side))
					}
				}
			}
			wanted := slices.Clone(events[day])
			slices.Sort(wanted)
			slices.Sort(actual)
			if !slices.Equal(actual, wanted) {
				t.Fatalf("通知差\n実装 %v\n研究 %v", actual, wanted)
			}
		})
	}
}
