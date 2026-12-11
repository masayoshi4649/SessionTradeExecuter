package night553

import (
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
)

// TestRealAbsorption は2026年10月1日の両商品原板で21:55:01の売り通知を再生成します。
//
// 引数 t (*testing.T) は試験状態です。返り値はありません。
func TestRealAbsorption(t *testing.T) {
	zone := time.FixedZone("JST", 9*3600)
	start := time.Date(2026, 10, 1, 17, 0, 0, 0, zone)
	want := start.Add(4*time.Hour + 55*time.Minute + time.Second)
	a := NewAddon(start, start.Add(5*time.Hour+30*time.Minute))
	f, err := os.Open("testdata/20261001_2130-2155.csv.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	read := csv.NewReader(g)
	if _, err = read.Read(); err != nil {
		t.Fatal(err)
	}
	count := 0
	for {
		row, err := read.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		at, err := time.ParseInLocation("2006-01-02T15:04:05", row[0], zone)
		if err != nil {
			t.Fatal(err)
		}
		values := [4]float64{}
		for i, s := range row[2:6] {
			if s == "" {
				continue
			}
			values[i], err = strconv.ParseFloat(s, 64)
			if err != nil {
				t.Fatal(err)
			}
		}
		q := Quote{At: at, Product: Instrument(row[1]), Bid: values[0], Ask: values[1], Price: values[2], Volume: values[3]}
		b := controller.Board{CurrentPriceTime: row[0]}
		if row[5] == "" {
			b.Raw = json.RawMessage(`{}`)
		}
		if row[6] == "1" {
			b.TradingVolumeTime = b.CurrentPriceTime
		}
		a.ObserveBook(q, b)
		if got := a.SignalsAt(at); len(got) != 0 {
			t.Fatalf("確認前の通知 %+v", got)
		}
		count++
	}
	if count != 11974 {
		t.Fatalf("原行数 %d", count)
	}
	// ----------------------------------------
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var resumed Addon
	if err = json.Unmarshal(b, &resumed); err != nil {
		t.Fatal(err)
	}
	for _, state := range []*Addon{a, &resumed} {
		got := state.SignalsAt(want)
		if len(got) != 1 || got[0].Product != TOPIX || got[0].Side != -1 || !got[0].First522 || got[0].Post524 || !got[0].At.Equal(want) {
			t.Fatalf("10月1日522との不一致 %+v", got)
		}
		if twice := state.SignalsAt(want); len(twice) > 0 {
			t.Fatalf("重複 %+v", twice)
		}
	}
}
