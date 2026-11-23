package strategy

import (
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rcResearchTrade は研究元帳の最小列です。価格・時計・原行のすべてを照合します。
type rcResearchTrade struct {
	Side, Status, Origin int
	Width, Net           float64
	RequestLine          int64   `json:"request_line"`
	EntryLine            int64   `json:"entry_line"`
	ExitLine             int64   `json:"exit_line"`
	EntryTime            float64 `json:"entry_time"`
	ExitTime             float64 `json:"exit_time"`
	EntryPrice           float64 `json:"entry_price"`
	ExitPrice            float64 `json:"exit_price"`
}

// rcResearchDay を指定するJSONは開始・終了と実際に約定した順の研究正本を持ちます。
type rcResearchDay struct {
	Start, End float64
	Trades     []rcResearchTrade
}

// replayRC20Day は研究の当時の入口通知と全気配を逐次再生し、実注文経路へフィルを通知します。
//
// 引数: t(*testing.T)、file(string) は対象日の研究元帳パスです。
// 返り値: int は照合した建玉数です。
func replayRC20Day(t *testing.T, file string) int {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var day rcResearchDay
	if err = json.Unmarshal(data, &day); err != nil {
		t.Fatal(err)
	}
	name := strings.TrimSuffix(filepath.Base(file), ".json")
	p := rcAccount(t, name, day.Start, day.End)
	source, err := os.Open(strings.TrimSuffix(file, ".json") + ".bin.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	gz, err := gzip.NewReader(source)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	// ----------------------------------------
	var row [22]byte
	tradeIndex := 0
	for {
		_, err = io.ReadFull(gz, row[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		now := float64(binary.LittleEndian.Uint32(row[:4]))
		bid, ask := float64(int32(binary.LittleEndian.Uint32(row[8:12]))), float64(int32(binary.LittleEndian.Uint32(row[12:16])))
		main, fallback := int(int8(row[18])), int(int8(row[19]))
		o := Observation{Index: int64(binary.LittleEndian.Uint32(row[4:8])), Reference: "NK225", Time: now, Received: now, Bid: bid, Ask: ask, QuoteOK: row[20] != 0}
		o.RC20 = RC20Decision{MainSide: main, MainWidth: float64(binary.LittleEndian.Uint16(row[16:18])), FallbackSide: fallback, FallbackWidth: 200, CancelPending: row[21] != 0}
		out, err := p.Observe(o, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range out {
			if tradeIndex >= len(day.Trades) {
				t.Fatalf("%s に余分な注文 %+v", name, s)
			}
			want := day.Trades[tradeIndex]
			sign := 1 - 2*want.Side
			price := ask
			if s.Side < 0 {
				price = bid
			}
			if s.Action == "new" {
				var evidence struct{ Reservation rcReservation }
				if err = json.Unmarshal(s.Evidence, &evidence); err != nil {
					t.Fatal(err)
				}
				wantReason := rcMain
				if want.Origin == 2 {
					wantReason = rcFallback
				}
				if s.Side != sign || s.Risk != want.Width || s.Time != want.EntryTime || s.SourceIndex != want.EntryLine ||
					price != want.EntryPrice || s.ReasonCode != wantReason || evidence.Reservation.Index != want.RequestLine {
					t.Fatalf("%s %d件目 新規: 結果 側%d 幅%.0f 時%.0f 原行%d 価格%.0f 判断行%d 理由%d / 正解 %+v", name, tradeIndex+1, s.Side, s.Risk, s.Time, s.SourceIndex, price, evidence.Reservation.Index, s.ReasonCode, want)
				}
			} else {
				wantReason := map[int]int{1: rcTake, 2: rcStop, 4: rcSession, 5: rcProtection}[want.Status]
				net := float64(sign)*(price-want.EntryPrice)*100 - 1077
				if s.Side != -sign || s.Time != want.ExitTime || s.SourceIndex != want.ExitLine || price != want.ExitPrice || s.ReasonCode != wantReason || net != want.Net {
					t.Fatalf("%s %d件目 返済: 結果 時%.0f 原行%d 価格%.0f 理由%d 収支%.0f / 正解 %+v", name, tradeIndex+1, s.Time, s.SourceIndex, price, s.ReasonCode, net, want)
				}
				tradeIndex++
			}
			rcFill(t, p, &s, price)
		}
	}
	if tradeIndex != len(day.Trades) || p.Core.Position.Quantity != 0 {
		t.Fatalf("%s 取得・返済 %d 正解%d", name, tradeIndex, len(day.Trades))
	}
	return tradeIndex
}

// TestRC20ResearchReplay は代表日の実口座、指定時は全日の実行口座を照合します。
//
// 引数: t(*testing.T)。環境変数 RC20_REPLAY_DIR は日別の入力ディレクトリです。
// 返り値: なし。外部データを持たない環境でも、同梱した2日を照合します。
func TestRC20ResearchReplay(t *testing.T) {
	folder := os.Getenv("RC20_REPLAY_DIR")
	if folder == "" {
		folder = filepath.Join("testdata", "rc20")
	}
	files, err := filepath.Glob(filepath.Join(folder, "*_Day.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("入力がありません %v", err)
	}
	count := 0
	for _, file := range files {
		count += replayRC20Day(t, file)
	}
	t.Logf("日経デイ%d場、%d建玉の新規と返済が研究元帳と一致", len(files), count)
}
