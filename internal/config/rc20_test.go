package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/masayoshi4649/SessionTradeExecuter/internal/rules"
)

// TestRC20ProductAndSession は日経3商品の日中だけでRC20を設定できることを旧形式と明示枠で検査します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20ProductAndSession(t *testing.T) {
	for method, count := range map[string]int{"RC20": 6, "RC20_CASH": 11, "RC20_POINTS": 11, rules.RC20OppositeMethod: 14, rules.RC20ReentryMethod: 14} {
		for _, product := range []string{"NK225", "NK225mini", "NK225micro", "TOPIX", "TOPIXmini"} {
			for _, phase := range []string{"Day", "Night"} {
				for _, explicit := range []bool{false, true} {
					cfg := Defaults()
					cfg.Products = standardProducts()
					cfg.Market = &SingleMarket{Product: product, MaxPerSide: 1}
					if explicit {
						cfg.Windows = []MethodWindow{{ID: phase, Session: phase, Start: "SESSION_START", End: "SESSION_END", Method: method}}
					} else if phase == "Day" {
						cfg.Methods.Day = method
					} else {
						cfg.Methods.Night = method
					}
					err := cfg.Validate()
					want := Reference(product) == "NK225" && phase == "Day"
					if (err == nil) != want {
						t.Fatalf("手法=%s、商品=%s、時間帯=%s、明示枠=%v、結果=%v", method, product, phase, explicit, err)
					}
					if want && len(cfg.RuleExpressionsForMethod("NK225", phase, method)) != count {
						t.Fatalf("%sの出口設定%d式を読めません", method, count)
					}
				}
			}
		}
	}
}

// TestRC20ExistingRuleDirectory は旧手法の復元指紋、未配置・改変ルールの取扱いを照合します。
//
// 引数: t(*testing.T) は試験の報告先です。返り値: なし。
func TestRC20ExistingRuleDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, profile := range rules.ProfileNames() {
		if profile != "rc20" {
			if err := os.WriteFile(filepath.Join(dir, rules.FileName(profile)), rules.Content(profile), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg := Defaults()
	cfg.Root, cfg.RuleEngine.Directory = dir, "."
	cfg.Market = &SingleMarket{Product: "NK225mini", MaxPerSide: 1}
	cfg.Methods.Day = "D07"
	if err := cfg.loadRules(); err != nil {
		t.Fatal(err)
	}
	original := cfg.Signature()
	cfg.Methods.Day = "RC20"
	if err := cfg.loadRules(); err == nil {
		t.Fatal("選択中のRC20に必須の式ファイルを省略できました")
	}
	if err := os.WriteFile(filepath.Join(dir, rules.FileName("rc20")), rules.Content("rc20"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.loadRules(); err != nil {
		t.Fatal(err)
	}
	cfg.Methods.Day = "D07"
	if got := cfg.Signature(); got != original {
		t.Fatal("使用していないRC20を追加しただけで、従来手法の復元指紋が変わりました")
	}
}
