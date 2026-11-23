# 研究入口の照合資料

2026年9月21日〜11月20日の日経ラージ、89セッション（デイ45・ナイト44）の確定5分足と、45デイの確定1分足・価格格子で最初の原行を抽出した。入力はJP_OSE_Data、期待値はFutureSignalResearchの固定199_02の純入口。1分足知得時の適格判断は15,530件、主634件、初参加補完候補2,743件。補完を実際に建てるかの判定は口座側で行う。

場ごとにID・限月・開始終了・Fiveを持ち、昼の場にOne・Ticksがある。各足は開始時刻・OHLC・出来高・出来高の既知判定を持つ。Ticksの8列は順に、ラージの価格時計、最終約定、最良買気配、最良売気配、研究主通知の方向、研究補完の方向、主の注文片幅、研究q0適格（1／0）。方向は買い1、売り−1、無し0。主と補完を同時に満たす行も元どおり保持した。

観測時刻は研究で使用した価格時計と公表遅延モデルである。実配信の到着遅延・途中欠測やminiの実約定をこの資料では再現しない。幅・方向・適格を逐次計算して照合するテストは `go test ./internal/rcsignal -run TestHistorical` 。返済と損益の照合は[RC20口座の資料](../../strategy/testdata/rc20/README.md)を参照する。

再生成時は、研究の試行228を再現した環境でNumPyを使用する。出力先に大きな原板を保存せず、参照される足と原行を抽出する。

```powershell
$research = (Get-Item '../FutureSignalResearch').FullName
$python = Join-Path $research 'work/複合テクニカル学習環境/Scripts/python.exe'
& $python -X utf8 'internal/rcsignal/testdata/照合入力を作る.py' --研究 $research --出力 'work/RC20入口照合/研究入口.json.gz'
$env:RC20_SIGNAL_FIXTURE = (Get-Item 'work/RC20入口照合/研究入口.json.gz').FullName
go test ./internal/rcsignal -run TestHistorical -count=1
Remove-Item Env:RC20_SIGNAL_FIXTURE
```
