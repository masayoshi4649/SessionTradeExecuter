package runner

import (
	"compress/gzip"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/config"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/controller"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/rcsignal"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/schedule"
)

//go:embed rc_history_seed.json.gz
var rcSeed string

// rcSessionBars は一つの限月・立会で確定済みの5分足を保持します。
type rcSessionBars struct {
	Session, Contract string
	Start, End        time.Time
	Bars              []controller.Candle
}

// rcMethod は日経199の共通入口を使用する手法を判別します。
//
// 引数: method(string) は時間枠の公開名または内部IDです。
// 返り値: bool は199_02の入口を共有する手法のとき真です。
func rcMethod(method string) bool {
	id, _ := config.ShortMethodID("NK225", method)
	return rules.IsRC20Method(id)
}

// rcConfigured は商品または時間帯の指定から日経199の前史が必要か調べます。
//
// 引数: cfg（config.Config）は当該商品の設定。
// 返り値: bool は日中にRC20を選ぶ枠がある場合に真です。
func rcConfigured(cfg config.Config) bool {
	if ref, _ := cfg.Selected(); ref != "NK225" {
		return false
	}

	for _, w := range cfg.MethodWindows() {
		if w.Session == "Day" && rcMethod(w.Method) {
			return true
		}
	}
	return false
}

// rcOnly は対象時間帯に必要な手法を調べ、日経だけの配信や軽量な指標計算を選べるか判定します。
//
// 引数: cfg（config.Config）は商品設定、session（string）は立会種別、空文字は全時間帯です。
// 返り値: bool はRC20があり、対象時間帯に併用する他の手法がなければ真です。
func rcOnly(cfg config.Config, session string) bool {
	if !rcConfigured(cfg) {
		return false
	}
	for _, w := range cfg.MethodWindows() {
		if (session == "" || w.Session == session) && w.Method != "" && !rcMethod(w.Method) {
			return false
		}
	}
	return true
}

// rcBar は足開始時計、確定済みの出来高と知得時計を入口に渡します。
//
// 引数: c（controller.Candle）は確定足、received（float64）は知得UNIX秒。
// 返り値: rcsignal.Bar は研究特徴の入力。
func rcBar(c controller.Candle, received float64) rcsignal.Bar {
	return rcsignal.Bar{Time: seconds(c.Time), Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume,
		VolumeKnown: c.VolumeComplete, Received: received}
}

// saveRCBars はこの端末で観測した当場の確定5分足を次の立会の暖機用に保存します。
//
// 引数: cfg（config.Config）は保存先、s（rcSessionBars）は当場のスナップショット、asOf（time.Time）は公表上限。
// 返り値: error は書込または同一場の限月の不一致。欠けた足で以前の履歴を削りません。
func saveRCBars(cfg config.Config, s rcSessionBars, asOf time.Time) error {
	start, end, ok := rcSessionTimes(s.Session)
	if !ok || !start.Equal(s.Start) || !end.Equal(s.End) || s.Contract == "" {
		return fmt.Errorf("日経5分足の場・限月が不正です")
	}
	dir := cfg.Path(filepath.Join(cfg.Runtime.DataDirectory, "確定足", "NK225"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// 日経3商品で同じ確定足を保存するため、読み込みから併合・置換までを排他します。
	lock, err := acquireFileLock(dir, true, true)
	if err != nil {
		return err
	}
	defer lock.Close()

	// ----------------------------------------
	file := filepath.Join(dir, s.Session+".json")
	var previous rcSessionBars
	data, err := os.ReadFile(file)
	if err == nil {
		if err = json.Unmarshal(data, &previous); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// ----------------------------------------
	s, err = mergeRCBars(previous, s, asOf)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".確定足-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(s)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), file)
}

// mergeRCBars は同一場の複数の履歴から利用可能な確定足を重複なく時刻順に揃えます。
//
// 引数: previous、incoming（rcSessionBars）は既知・新着履歴、asOf（time.Time）は公表済みの上限です。
// 返り値: rcSessionBars と限月・セッションが不一致の場合のerrorです。
func mergeRCBars(previous, incoming rcSessionBars, asOf time.Time) (rcSessionBars, error) {
	if previous.Session != "" && (previous.Session != incoming.Session || previous.Contract != incoming.Contract ||
		!previous.Start.Equal(incoming.Start) || !previous.End.Equal(incoming.End)) {
		return rcSessionBars{}, fmt.Errorf("保存済み5分足と追加分の限月・立会が異なります: %s", incoming.Session)
	}
	byTime := make(map[int64]controller.Candle, len(previous.Bars)+len(incoming.Bars))
	for index, batch := range [][]controller.Candle{previous.Bars, incoming.Bars} {
		for _, bar := range batch {
			finish := bar.Time.Add(5 * time.Minute)
			if !bar.Closed || bar.Time.Before(incoming.Start) || finish.After(incoming.End) ||
				(index == 1 && finish.After(asOf)) || bar.Time.Sub(incoming.Start)%(5*time.Minute) != 0 {
				continue
			}
			byTime[bar.Time.Unix()] = bar
		}
	}
	incoming.Bars = make([]controller.Candle, 0, len(byTime))
	for _, bar := range byTime {
		incoming.Bars = append(incoming.Bars, bar)
	}
	sort.Slice(incoming.Bars, func(i, j int) bool { return incoming.Bars[i].Time.Before(incoming.Bars[j].Time) })
	return incoming, nil
}

// rcCandleBatch は公表済み足を知得時刻付きで当日エンジンへ渡します。
//
// 引数: engine（*rcsignal.Engine）、interval（int、分）、data（controller.Candles）、received（time.Time）は実受信、
// historical（bool）は当日履歴暖機の名目時計を使うか。返り値: なし。
func rcCandleBatch(engine *rcsignal.Engine, interval int, data controller.Candles, received time.Time, historical bool) {
	bars := make([]rcsignal.Bar, 0, len(data.Data))
	for _, c := range data.Data {
		finish := c.Time.Add(time.Duration(interval) * time.Minute)
		if !c.Closed || c.Time.Before(data.Snapshot.Session.StartsAt) || !c.Time.Before(data.Snapshot.Session.EndsAt) ||
			finish.After(data.Snapshot.AsOf) || finish.After(received) {
			continue
		}
		known := seconds(received)
		if historical {
			known = seconds(finish) + 60
		}
		bars = append(bars, rcBar(c, known))
	}
	engine.Candles(interval, bars)
}

// rcSeedSessions は配布物に同梱した指標初期化用の確定足だけを解凍します。
//
// 引数 extra（...string）は手法専用の追加gzip。返り値は確定足群（[]rcSessionBars）と解凍エラーです。
func rcSeedSessions(extra ...string) ([]rcSessionBars, error) {
	var sessions []rcSessionBars
	for _, source := range append([]string{rcSeed}, extra...) {
		z, err := gzip.NewReader(strings.NewReader(source))
		if err != nil {
			return nil, err
		}
		var batch []rcSessionBars
		err = json.NewDecoder(z).Decode(&batch)
		closeErr := z.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		sessions = append(sessions, batch...)
	}
	return sessions, nil
}

// rcExternalSession は過去場のCSVと板冒頭の銘柄コードを読み、限月を確定します。
//
// 引数: dir・id（string）は日経原板の親と対象場、start・end（time.Time）は立会境界。
// 返り値: rcSessionBars と記録に矛盾がある場合のerror。
func rcExternalSession(dir, id string, start, end time.Time) (rcSessionBars, error) {
	s := rcSessionBars{Session: id, Start: start, End: end}
	f, err := os.Open(filepath.Join(dir, id, "book.jsonl.gz"))
	var input io.Reader
	if err == nil {
		defer f.Close()
		z, e := gzip.NewReader(f)
		if e != nil {
			return s, e
		}
		defer z.Close()
		input = z
	} else if os.IsNotExist(err) {
		f, err = os.Open(filepath.Join(dir, id, "book.jsonl"))
		if err != nil {
			return s, err
		}
		defer f.Close()
		input = f
	} else {
		return s, err
	}
	var header struct{ Symbol string }
	if err = json.NewDecoder(input).Decode(&header); err != nil {
		return s, err
	}
	if header.Symbol == "" {
		return s, fmt.Errorf("%sの限月コードが空です", id)
	}
	s.Contract = header.Symbol
	// ----------------------------------------
	prices, err := os.Open(filepath.Join(dir, id, "candle_5min.csv"))
	if err != nil {
		return s, err
	}
	defer prices.Close()
	reader := csv.NewReader(prices)
	names, err := reader.Read()
	if err != nil {
		return s, err
	}
	if strings.TrimPrefix(strings.Join(names, ","), "\uFEFF") != "time,open,high,low,close,volume,volume_complete,closed" {
		return s, fmt.Errorf("%sの5分足の列が不正です", id)
	}
	for {
		row, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return s, e
		}
		closed, e := strconv.ParseBool(row[7])
		if e != nil {
			return s, e
		}
		if !closed {
			continue
		}
		at, e := time.Parse(time.RFC3339Nano, row[0])
		if e != nil {
			return s, e
		}
		if at.Before(start) || !at.Before(end) {
			continue
		}
		c := controller.Candle{Time: at, Closed: true}
		c.VolumeComplete, e = strconv.ParseBool(row[6])
		if e != nil {
			return s, e
		}
		for i, v := range []*float64{&c.Open, &c.High, &c.Low, &c.Close, &c.Volume} {
			*v, e = strconv.ParseFloat(row[i+1], 64)
			if e != nil {
				return s, e
			}
		}
		s.Bars = append(s.Bars, c)
	}
	return s, nil
}

// rcSessionTimes は研究履歴の場名を日本時間のデイ・ナイト範囲に変換します。
//
// 引数: id（string）は開始日のYYYY-MM-DD_Dayまたは_Night。
// 返り値: time.Time二つは開始・終了、boolは場名が有効か。
func rcSessionTimes(id string) (time.Time, time.Time, bool) {
	name, kind, ok := strings.Cut(id, "_")
	day, err := time.ParseInLocation("2006-01-02", name, time.FixedZone("JST", 9*3600))
	if !ok || err != nil {
		return time.Time{}, time.Time{}, false
	}
	if kind == "Day" {
		return day.Add(8*time.Hour + 45*time.Minute), day.Add(15*time.Hour + 45*time.Minute), true
	}
	if kind == "Night" {
		return day.Add(17 * time.Hour), day.Add(30 * time.Hour), true
	}
	return time.Time{}, time.Time{}, false
}

// loadLocalRCBars は完結済みの場の保存足を読み、同じラージの履歴へ併合します。
//
// 引数: local(string)は確定足保存先、before(time.Time)は当場の開始、sessions(map[string]rcSessionBars)は併合先です。
// 返り値: errorは読込、場名の検査又は併合の失敗です。
func loadLocalRCBars(local string, before time.Time, sessions map[string]rcSessionBars) error {
	if _, err := os.Stat(local); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lock, err := acquireFileLock(local, false, true)
	if err != nil {
		return err
	}
	defer lock.Close()

	// ----------------------------------------
	files, err := filepath.Glob(filepath.Join(local, "*.json"))
	if err != nil {
		return err
	}
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".json")
		start, end, ok := rcSessionTimes(id)
		if !ok || end.After(before) {
			continue
		}
		data, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		var s rcSessionBars
		if e = json.Unmarshal(data, &s); e != nil {
			return e
		}
		if s.Session != id || !s.Start.Equal(start) || !s.End.Equal(end) || s.Contract == "" {
			return fmt.Errorf("%sの保存足と場名が一致しません", file)
		}
		sessions[id], e = mergeRCBars(sessions[id], s, end)
		if e != nil {
			return e
		}
	}
	return nil
}

// prepareRCEntry は同限月の完結済みの場だけを昇順に渡し、その後に当日の足を受け付けます。
//
// 引数: cfg（config.Config）は前史の場所、p（schedule.Plan）は当場、symbol（string）はラージの銘柄コード、
// extra（...string）は手法別の追加種です。
// 返り値: *rcsignal.Engine は当日用の入口、error は前史読込の不整合。
func prepareRCEntry(cfg config.Config, p schedule.Plan, symbol string, extra ...string) (*rcsignal.Engine, error) {
	if symbol == "" {
		return nil, fmt.Errorf("RC20のラージ限月を確認できません")
	}
	seed, err := rcSeedSessions(extra...)
	if err != nil {
		return nil, err
	}
	sessions := map[string]rcSessionBars{}
	for _, s := range seed {
		if !s.End.After(p.Start) {
			sessions[s.Session] = s
		}
	}
	local := cfg.Path(filepath.Join(cfg.Runtime.DataDirectory, "確定足", "NK225"))
	if err = loadLocalRCBars(local, p.Start, sessions); err != nil {
		return nil, err
	}

	// ----------------------------------------
	if cfg.Runtime.RC20HistoryDirectory != "" {
		dir := cfg.Path(cfg.Runtime.RC20HistoryDirectory)
		items, e := os.ReadDir(dir)
		if e != nil {
			return nil, e
		}
		for _, item := range items {
			id := item.Name()
			start, end, ok := rcSessionTimes(id)
			if !item.IsDir() || !ok || end.After(p.Start) {
				continue
			}
			s, e := rcExternalSession(dir, id, start, end)
			if e != nil {
				return nil, fmt.Errorf("RC20前史 %s: %w", id, e)
			}
			sessions[id], e = mergeRCBars(sessions[id], s, end)
			if e != nil {
				return nil, e
			}
		}
	}
	ordered := make([]string, 0, len(sessions))
	for id, s := range sessions {
		if s.Contract == symbol {
			ordered = append(ordered, id)
		}
	}
	sort.Strings(ordered)
	engine := rcsignal.New(p.ID, symbol, seconds(p.Start), seconds(p.End))
	for _, id := range ordered {
		s := sessions[id]
		bars := make([]rcsignal.Bar, 0, len(s.Bars))
		for _, c := range s.Bars {
			if c.Closed && !c.Time.Before(s.Start) && c.Time.Before(s.End) {
				bars = append(bars, rcBar(c, seconds(c.Time.Add(5*time.Minute))))
			}
		}
		if err = engine.Prime(id, symbol, seconds(s.Start), seconds(s.End), bars); err != nil {
			return nil, err
		}
	}
	return engine, nil
}
