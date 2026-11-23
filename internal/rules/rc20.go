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

// ExecutionProduct は固定枚数・商品単位で校正した手法の発注商品を返します。
//
// 引数: profile(string) はルールの内部IDです。
// 返り値: string は限定した商品名、空なら同じ参照銘柄の既存商品を共用できます。
func ExecutionProduct(profile string) string {
	if profile == "rc20" {
		return "NK225mini"
	}
	return ""
}
