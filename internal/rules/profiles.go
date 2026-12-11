package rules

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

var profileDefaults sync.Map

// Night553Method は日経225系とTOPIX系が共有する夜間専用手法の公開名です。
const Night553Method = "NIGHT_553"

// Night553Profile は外部設定の照合に使う夜間553の内部名です。
const Night553Profile = "night_553"

// ProfileNames は配布する既存手法の一覧を返します。
//
// 引数: なし。返り値: []stringは互換用の内部名です。利用者向けにはName/FileNameを使用します。
func ProfileNames() []string {
	return []string{Night553Profile, RC20ReentryProfile, RC20OppositeProfile, "rc20_points", "rc20_cash", "rc20", "d164_15", "p164_06", "u165_03", "s01", "p05", "d07", "tg04", "pg04", "t06_topix", "t06_nk225", "t04", "u06"}
}

// Name は銘柄を含む公開手法名を返します。
//
// 引数: profile(string)は内部名。返り値: stringは銘柄_ID、未知なら空文字です。
func Name(profile string) string {
	switch profile {
	case Night553Profile:
		return Night553Method
	case RC20OppositeProfile:
		return "NK225_" + RC20OppositeMethod
	case RC20ReentryProfile:
		return "NK225_" + RC20ReentryMethod
	case "rc20_points":
		return "NK225_RC20_POINTS"
	case "rc20_cash":
		return "NK225_RC20_CASH"
	case "rc20":
		return "NK225_RC20"
	case "d164_15":
		return "NK225_D164_15"
	case "p164_06":
		return "NK225_P164_06"
	case "u165_03":
		return "NK225_U165_03"
	case "s01":
		return "NK225_S01"
	case "p05":
		return "NK225_P05"
	case "d07":
		return "NK225_D07"
	case "tg04":
		return "NK225_TG04"
	case "pg04":
		return "NK225_PG04"
	case "t06_nk225":
		return "NK225_T06"
	case "t06_topix":
		return "TOPIX_T06"
	case "t04":
		return "TOPIX_T04"
	case "u06":
		return "NK225_U06"
	}
	return ""
}

// FileName は公開手法名に対応する実ルールのファイル名です。
//
// 引数: profile(string)は内部名。返り値: stringはTOML名、未知なら空文字です。
func FileName(profile string) string {
	if name := Name(profile); name != "" {
		return name + ".toml"
	}
	return ""
}

// Name は読み込んだ条件の公開手法名を返します。
//
// 引数: なし。返り値: stringは銘柄_IDです。
func (s *Set) Name() string {
	if s == nil {
		return ""
	}
	return Name(s.profile)
}

// SpecsFor は手法の変数名と標準式を返します。
//
// 引数: profile(string)。返り値: []Spec、未知名ではnilです。
func SpecsFor(profile string) []Spec {
	var items []Spec
	switch profile {
	case Night553Profile:
		// 研究版553には外部から上書き可能な式がありません。
		return []Spec{}
	case RC20ReentryProfile, RC20OppositeProfile, "rc20_points":
		items = append(rc20Specs(), rc20PointSpecs()...)
		if profile == RC20ReentryProfile {
			items = append(items,
				Spec{"rc20.reentry_mp_guard", "固定損切り直後の同方向MPで、直前1分足実体と直前3分間の終値位置がともに逆向きの場合は見送ります。必要な3分が欠ける場合も見送ります。", "true", "bool", nil},
				Spec{"rc20.reentry_stop_window_sec", "直近2件の固定損切りを短時間の連続損失とみなす実約定間隔の上限（秒、等号を含む）。", "1800.0", "number", nil},
				Spec{"rc20.reentry_pause_sec", "短時間に固定損切りが2回続いた後、2件目の実約定から新規を休む秒数。0でこの休止だけを解除します。", "1800.0", "number", nil})
		}
		if profile == RC20OppositeProfile {
			items = append(items,
				Spec{"rc20.opposite_exit", "建玉後の正式な反対主通知で返済を判断します。moveは清算側の粗順行幅、signal_widthは反対主通知の片幅、opposite_pairは短時間内に同じ反対方向の主通知が2回続くと真です。", "move < 0.0 && opposite_pair", "bool", map[string]any{"move": 0.0, "signal_width": 0.0, "opposite_pair": false}},
				Spec{"rc20.opposite_reverse", "早期返済の実約定後、元の反対主通知の有効期限内に1枚だけ反転新規を許可します。", "false", "bool", nil},
				Spec{"rc20.opposite_wait", "早期返済の実約定から、元玉の清算側が元の建値から上下1Rに達するまで新規を待ちます。反転新規を許可する場合はfalseです。", "true", "bool", nil})
		}
	case "rc20_cash":
		items = append(rc20Specs(), rc20CashSpecs()...)
	case "rc20":
		items = rc20Specs()
	case "d164_15":
		items = append(append(Specs(), s01Specs()...), d16415Specs()...)
	case "p164_06":
		items = append(append(Specs(), p05Specs()...), p16406Specs()...)
	case "u165_03":
		items = append(Specs(), u16503Specs()...)
	case "s01":
		items = append(Specs(), s01Specs()...)
	case "p05":
		items = append(Specs(), p05Specs()...)
	case "d07":
		return Specs()
	case "tg04", "pg04":
		items = researchSpecs(profile)
	case "t06_topix", "t06_nk225", "t04", "u06":
		items = legacySpecs(profile)
	default:
		return nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

// DefaultFor は標準ルールを手法ごとに一度だけ構成して共有します。
//
// 引数: profile(string)。返り値: *Setとerrorです。
func DefaultFor(profile string) (*Set, error) {
	if profile == "d07" {
		return Default()
	}
	if prior, ok := profileDefaults.Load(profile); ok {
		return prior.(*Set), nil
	}
	expressions := map[string]string{}
	for _, spec := range SpecsFor(profile) {
		expressions[spec.ID] = spec.Expression
	}
	set, err := CompileFor(profile, expressions)
	if err != nil {
		return nil, err
	}
	stored, _ := profileDefaults.LoadOrStore(profile, set)
	return stored.(*Set), nil
}

// Profile は同じ式でも銘柄・昼夜の混用を防ぐ手法名を返します。
//
// 引数: なし。返り値: stringは手法名です。
func (s *Set) Profile() string {
	if s == nil {
		return ""
	}
	return s.profile
}

// SelectProfile は銘柄と昼夜手法IDに対応するルールファイル名を選びます。
//
// 引数: reference/kind/method(string)。返り値: stringとerrorです。
func SelectProfile(reference, kind, method string) (string, error) {
	if method == Night553Method && kind == "Night" && (reference == "NK225" || reference == "TOPIX") {
		return Night553Profile, nil
	}
	if strings.HasPrefix(method, "NK225_") || strings.HasPrefix(method, "TOPIX_") {
		prefix, id, _ := strings.Cut(method, "_")
		if prefix != reference {
			return "", fmt.Errorf("ルール銘柄%sを%sへ適用できません", prefix, reference)
		}
		method = id
	}
	if reference == "NK225" && (kind == "Day" || kind == "Night") {
		if method == "D07" || method == "TG04" || method == "PG04" {
			return strings.ToLower(method), nil
		}
	}
	switch reference + "/" + kind + "/" + method {
	case "NK225/Day/" + RC20OppositeMethod:
		return RC20OppositeProfile, nil
	case "NK225/Day/" + RC20ReentryMethod:
		return RC20ReentryProfile, nil
	case "NK225/Day/RC20_POINTS":
		return "rc20_points", nil
	case "NK225/Day/RC20_CASH":
		return "rc20_cash", nil
	case "NK225/Day/RC20":
		return "rc20", nil
	case "NK225/Day/D164_15":
		return "d164_15", nil
	case "NK225/Night/P164_06":
		return "p164_06", nil
	case "NK225/Night/U165_03":
		return "u165_03", nil
	case "NK225/Day/S01":
		return "s01", nil
	case "TOPIX/Day/T06":
		return "t06_topix", nil
	case "NK225/Day/T06":
		return "t06_nk225", nil
	case "TOPIX/Night/T04":
		return "t04", nil
	case "NK225/Night/P05":
		return "p05", nil
	case "NK225/Night/U06":
		return "u06", nil
	}
	return "", fmt.Errorf("%s/%s/%sのルールはありません", reference, kind, method)
}
