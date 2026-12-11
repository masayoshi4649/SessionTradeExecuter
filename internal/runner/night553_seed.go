package runner

import _ "embed"

// night553Seed は仮想315だけに追加する、ラージの完了済みセッションの5分足です。
// 共通種より後の場を収録し、当夜以後の場と異なる限月はprepareRCEntryで除外します。
// 更新時は日経ラージ原板ディレクトリをNIGHT553_SEED_SOURCE、収録最終場をNIGHT553_SEED_THROUGHへ指定し、
// go test ./internal/runner -run ^TestRegenerateNight553Seed$ -count=1 を実行します。
//
//go:embed night553_seed.json.gz
var night553Seed string
