package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// TestCatalogWindowsByProductFamily は標準手法の候補と時間帯枠の検証結果を全5商品で照合します。
//
// 引数: t(*testing.T) は試験の報告先です。
// 返り値: なし。
func TestCatalogWindowsByProductFamily(t *testing.T) {
	cfg := Defaults()
	cfg.Root, cfg.RuleEngine.Directory = t.TempDir(), "."
	for _, profile := range rules.ProfileNames() {
		if err := os.WriteFile(filepath.Join(cfg.Root, rules.FileName(profile)), rules.Content(profile), 0600); err != nil {
			t.Fatal(err)
		}
	}
	choices, err := ListRuleChoices(cfg)
	if err != nil || len(choices) != len(rules.ProfileNames()) {
		t.Fatalf("標準手法の候補がそろいません。件数=%d、エラー=%v", len(choices), err)
	}

	// ----------------------------------------
	families := map[string][]string{
		"NK225": {"NK225", "NK225mini", "NK225micro"},
		"TOPIX": {"TOPIX", "TOPIXmini"},
	}
	for _, choice := range choices {
		if !choice.Supported || (!choice.Day && !choice.Night) || (len(families[choice.Reference]) == 0 && len(choice.Products) == 0) {
			t.Fatalf("標準手法に選択可能な商品・時間帯がありません。候補=%+v", choice)
		}
		for _, session := range []string{"Day", "Night"} {
			window := MethodWindow{ID: session, Session: session, Start: "SESSION_START", End: "SESSION_END", Method: choice.Name}
			switch choice.Name {
			case "NK225_P05", "NK225_P164_06":
				window.End = "US_OPEN-00:15"
			case "NK225_U165_03":
				window.Start = "US_OPEN+00:15"
			}
			cfg.Windows = []MethodWindow{window}
			for reference, products := range families {
				for _, product := range products {
					offered := reference == choice.Reference
					if choice.Name == rules.Night553Method {
						offered = true
						if !reflect.DeepEqual(choice.Products, []string{"NK225", "NK225mini", "NK225micro", "TOPIX", "TOPIXmini"}) || choice.Day || !choice.Night {
							t.Fatalf("553の商品・時間帯が不正です: %+v", choice)
						}
					}
					want := offered && ((session == "Day" && choice.Day) || (session == "Night" && choice.Night))
					cfg.Market = &SingleMarket{Product: product, MaxPerSide: 1}
					if err := cfg.ValidateMethodWindows(); (err == nil) != want {
						t.Fatalf("手法=%s、商品=%s、時間帯=%s、選択可の期待=%t、エラー=%v", choice.Name, product, session, want, err)
					}
				}
			}
		}
	}
}

// TestRuleDirectorySelection は手法ファイルの選択・独立性・読み込み後の固定を検査します。
//
// 引数: t(*testing.T)。返り値: なし。
func TestRuleDirectorySelection(t *testing.T) {
	directory := t.TempDir()
	for _, profile := range rules.ProfileNames() {
		if err := os.WriteFile(filepath.Join(directory, rules.FileName(profile)), rules.Content(profile), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := Defaults()
	c.Root = directory
	c.RuleEngine.Directory = "."
	if err := c.loadRules(); err != nil {
		t.Fatal(err)
	}
	if len(c.RuleDocuments()) != len(rules.ProfileNames()) {
		t.Fatal("全手法がありません")
	}
	for _, row := range [][4]string{{"NK225", "D07", "PG04", "d07"}, {"NK225", "D07", "P05", "d07"}, {"TOPIX", "T06", "T04", "t06_topix"}, {"NK225", "T06", "U06", "t06_nk225"}} {
		c.Methods = Methods{Day: row[1], Night: row[2]}
		if !reflect.DeepEqual(c.RuleExpressionsFor(row[0], "Day"), c.RuleSets[row[3]].Expressions()) {
			t.Fatal("銘柄別の式を選べません", row)
		}
		profile, _ := rules.SelectProfile(row[0], "Night", row[2])
		if !reflect.DeepEqual(c.RuleExpressionsFor(row[0], "Night"), c.RuleSets[profile].Expressions()) {
			t.Fatal("夜間の式を選べません", row)
		}
	}
	hash := c.RuleHash()
	if err := os.WriteFile(filepath.Join(directory, "NK225_TG04.toml"), []byte("壊れた内容"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.RuleHash() != hash {
		t.Fatal("読込後に条件が変わりました")
	}
	if err := c.loadRules(); err == nil {
		t.Fatal("不正な実ルールを受理しました")
	}
}
