package rules

// rc20Specs は日経199_02の幅と保有時の保護を組み合わせるRC20の出口式を返します。
//
// 引数: なし。返り値: []Spec は単純利確・損切と、広幅・反対通知による狭幅追尾の定義です。
// move は清算側の順行幅、peak は取得後の最大順行幅、width は入口で決まった注文片幅です。
func rc20Specs() []Spec {
	peak := map[string]any{"peak": 0.0, "width": 0.0}
	move := map[string]any{"move": 0.0, "width": 0.0}
	return []Spec{
		{"rc20.target", "元の片幅まで順行したら固定利確します。", "move >= width", "bool", move},
		{"rc20.stop", "元の片幅まで逆行したら固定損切りします。", "move <= -width", "bool", move},
		{"rc20.broad_arm", "元の片幅の95%まで順行すると広い追尾を起動します。", "peak >= 0.95 * width", "bool", peak},
		{"rc20.broad_floor", "広い追尾の床は元の片幅の80%戻り、利益方向20ptを下限とします。", "max(20.0, peak - 0.80 * width)", "number", peak},
		{"rc20.narrow_arm", "反対主通知が連続し、一度0.25R順行、現在も20pt以上順行していれば狭い追尾を起動します。", "opposite_pair && peak >= 0.25 * width && move >= 20.0", "bool", map[string]any{"opposite_pair": false, "peak": 0.0, "width": 0.0, "move": 0.0}},
		{"rc20.narrow_floor", "狭い追尾の床は元の片幅の25%戻り、利益方向20ptを下限とします。", "max(20.0, peak - 0.25 * width)", "number", peak},
	}
}

// rc20CashSpecs は日経mini一枚の円建て評価に用いる往復費用と利益保護の閾値を返します。
//
// 引数: なし。返り値: []Spec は元のRC20に加える設定です。
func rc20CashSpecs() []Spec {
	return []Spec{
		{"rc20.cash_cost_yen", "一枚の清算側評価から引く往復費用円。運転器既定は片道38円の二注文。研究用の滑り込み比較は1077円。", "76.0", "number", nil},
		{"rc20.cash_arm_yen", "一日を通して円額追尾を開始する費用後含み益（円）。", "30000.0", "number", nil},
		{"rc20.cash_giveback_yen", "円額追尾が起動した後の最高益から許す反落（円）。", "7500.0", "number", nil},
		{"rc20.window_arm_yen", "14時30分以上15時未満の窓内で利益保護を起動する費用後含み益（円）。", "15000.0", "number", nil},
		{"rc20.window_fraction", "終盤の窓内最高益に掛ける利益床の割合。", "0.5", "number", nil},
	}
}

// rc20PointSpecs は清算側の順行幅で判断する追尾の設定を返します。
//
// 引数: なし。
// 返り値: []Spec は往復費用幅、終日・終盤の起動幅、許容する反落幅と終盤の保護割合です。
func rc20PointSpecs() []Spec {
	return []Spec{
		{"rc20.cost_pt", "清算側の順行幅から引く1枚当たりの往復費用幅（pt）。mini端末は0.76、研究条件は10.77。", "0.76", "number", nil},
		{"rc20.trail_arm_pt", "終日の追尾を起動する費用後の最大順行幅（pt）。", "300.0", "number", nil},
		{"rc20.giveback_pt", "追尾を起動した後に最高順行幅から許す反落幅（pt）。", "75.0", "number", nil},
		{"rc20.window_arm_pt", "14時30分以上15時未満の窓内で保護を起動する費用後の順行幅（pt）。", "150.0", "number", nil},
		{"rc20.window_fraction", "終盤の窓内での費用後最高順行幅に掛ける保護割合。", "0.5", "number", nil},
	}
}

// IsRC20Profile は日経199の入口とRC20の口座を使う内部プロファイルを判別します。
//
// 引数: profile(string) は内部の小文字IDです。
// 返り値: bool はRC20のいずれかの出口を選んだ場合に真です。
func IsRC20Profile(profile string) bool {
	return profile == "rc20" || profile == "rc20_cash" || profile == "rc20_points"
}

// ExecutionProduct は固定枚数・商品単位で校正した手法の発注商品を返します。
//
// 引数: profile(string) はルールの内部IDです。
// 返り値: string は限定した商品名、空なら同じ参照銘柄の既存商品を共用できます。
func ExecutionProduct(profile string) string {
	if IsRC20Profile(profile) {
		return "NK225mini"
	}
	return ""
}
