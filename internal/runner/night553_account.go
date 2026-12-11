package runner

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/night553"
	"github.com/masayoshi4649/SessionTradeExecuter/internal/strategy"
	_ "modernc.org/sqlite"
)

// nightAccount は商品別の端末が共用する、一夜一枚の注文枠と元壁である。
type nightAccount struct {
	Policy         *night553.Policy
	Owner, EntryID string
	OrderProduct   string `json:",omitempty"`
	Fills          map[string]bool
}

type nightLedger struct {
	db          *sql.DB
	start, open time.Time
	session     string
}

// openNightLedger は同じ保存先・運転モードの各商品を一つのSQLiteに接続する。
//
// 引数は共有ディレクトリ dir（string）。返り値は台帳（*nightLedger）とエラー（error）。
func openNightLedger(dir string) (*nightLedger, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "night553.sqlite"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{"PRAGMA busy_timeout=10000", "PRAGMA journal_mode=WAL", "CREATE TABLE IF NOT EXISTS night(session TEXT PRIMARY KEY, state BLOB NOT NULL)"} {
		if _, err = db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &nightLedger{db: db}, nil
}

// change は書込ロック取得後に現状を読み、異なる商品の予約・約定・返済を直列化する。
//
// 引数は更新関数 fn（func(*nightAccount) error）。返り値は永続化結果（error）。
func (l *nightLedger) change(fn func(*nightAccount) error) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT OR IGNORE INTO night(session,state) VALUES(?,X'')", l.session); err != nil {
		return err
	}
	var raw []byte
	if err = tx.QueryRow("SELECT state FROM night WHERE session=?", l.session).Scan(&raw); err != nil {
		return err
	}
	s := nightAccount{Policy: night553.NewPolicy(l.start, l.open), Fills: map[string]bool{}}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if s.Policy == nil || s.Fills == nil {
			return fmt.Errorf("553共有台帳の状態が欠けています")
		}
	}
	if err = fn(&s); err != nil {
		return err
	}
	next, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, next) {
		if _, err = tx.Exec("UPDATE night SET state=? WHERE session=?", next, l.session); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// owns は予約を取った運転と発注商品を照合する。旧版の台帳は所有名前空間で照合する。
//
// 引数は当該商品を運転する m（*marketRuntime）。返り値は所有の一致（bool）。
func (s *nightAccount) owns(m *marketRuntime) bool {
	return s.Owner != "" && s.Owner == m.Saved.Namespace &&
		(s.OrderProduct == "" || s.OrderProduct == m.Portfolio.Config.Product)
}

// observes は同じラージを受信する複数端末のうち、共有状態に板を反映する運転を選ぶ。
//
// 引数は運転 m（*marketRuntime）。返り値は価格を反映するか（bool）。
func (s *nightAccount) observes(m *marketRuntime) bool {
	ref := night553.Instrument(m.Reference)
	if !s.Policy.NeedsQuote(ref) {
		return false
	}
	if (s.Policy.Pending != nil && s.Policy.Pending.Product == ref) ||
		(s.Policy.Holding != nil && s.Policy.Holding.Product == ref) {
		// 同秒内の物理行を二つの配信で二重に再生し、半値保護を誤発動させない。
		return s.owns(m)
	}
	// 返済後のTOPIX元壁は、同じラージを受ける端末からも到達を確認できる。
	return true
}

// observeWallIfNeeded は他のTOPIX商品が保護返済したあとの元壁を読み取る。
//
// 引数は運転 m（*marketRuntime）。返り値は観測の要否（bool）と読取エラー（error）。
func (l *nightLedger) observeWallIfNeeded(m *marketRuntime) (bool, error) {
	var raw []byte
	if err := l.db.QueryRow("SELECT state FROM night WHERE session=?", l.session).Scan(&raw); err != nil {
		return false, err
	}
	var s nightAccount
	if err := json.Unmarshal(raw, &s); err != nil {
		return false, err
	}
	if s.Policy == nil {
		return false, fmt.Errorf("553共有台帳の状態が欠けています")
	}
	return s.observes(m), nil
}

// nightFill は発注商品で確認した実約定を共有口座へ一度だけ反映する。
//
// 引数は商品運転 m（*marketRuntime）と約定 f（strategy.Fill）。返り値は所有権の照合結果（error）。
func (a *app) nightFill(m *marketRuntime, f strategy.Fill) error {
	if !uses553(m) {
		return nil
	}
	if a.nightLedger == nil {
		return fmt.Errorf("553の共有枠がありません")
	}
	return a.nightLedger.change(func(s *nightAccount) error {
		// 旧台帳の素の約定IDも受け付け、新規分は商品と注文まで区別する。
		key := f.SignalID + "\x00" + f.ExecutionID
		if s.Fills[key] || s.Fills[f.ExecutionID] {
			return nil
		}
		if !s.owns(m) {
			return fmt.Errorf("553の約定所有者が共有枠と一致しません")
		}
		order := m.Portfolio.Orders[f.SignalID].Signal
		if order.Action == "new" {
			if s.EntryID != order.ID || s.Policy.Pending == nil {
				return fmt.Errorf("553新規約定の予約を照合できません")
			}
			s.Policy.OnEntryFill(timeFrom(f.Time), f.Price)
		} else {
			if s.Policy.Holding == nil {
				return fmt.Errorf("553返済約定の建玉を照合できません")
			}
			if trigger := s.Policy.TriggeredAt; !trigger.IsZero() && timeFrom(f.Time).Unix()-trigger.Unix() > 30 {
				s.Policy.Halted = true
			}
			s.Policy.OnExitFill(timeFrom(f.Time), f.Price)
			s.Owner, s.EntryID, s.OrderProduct = "", "", ""
		}
		s.Fills[key] = true
		a.nightTracked = s.observes(m)
		return nil
	})
}

// nightCancellation は期限切れ・受付拒否・取消確定の後で未約定の共有予約を解除する。
//
// 引数は運転 m（*marketRuntime）。返り値は共有予約の照合結果（error）。
func (a *app) nightCancellation(m *marketRuntime) error {
	if !uses553(m) || a.nightOrder == "" || a.nightLedger == nil {
		return nil
	}
	order := m.Portfolio.Orders[a.nightOrder]
	if order == nil || !order.Done {
		return nil
	}
	if order.Filled == 0 {
		if err := a.nightLedger.change(func(s *nightAccount) error {
			if s.owns(m) && s.EntryID == order.Signal.ID {
				s.Policy.OnEntryCancel(time.Now())
				s.Owner, s.EntryID, s.OrderProduct = "", "", ""
			}
			return nil
		}); err != nil {
			return err
		}
	}
	a.nightOrder = ""
	return nil
}
