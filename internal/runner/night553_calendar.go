package runner

import (
	"strings"
	"time"
)

// nightUSOpen はNYSE公表暦とニューヨークの現地時刻から現物寄付を求める。
// 出典 https://www.nyse.com/trade/hours-calendars （2026年12月7日確認）。
//
// 引数は大阪の立会開始 start（time.Time）。返り値は予定寄付き（time.Time）、休場・暦外はゼロ。
func nightUSOpen(start time.Time) time.Time {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		return time.Time{}
	}
	jst := start.In(time.FixedZone("JST", 9*3600))
	holidays := map[int]string{
		2026: "01-01 01-19 02-16 04-03 05-25 06-19 07-03 09-07 11-26 12-25",
		2027: "01-01 01-18 02-15 03-26 05-31 06-18 07-05 09-06 11-25 12-24",
		2028: "01-17 02-21 04-14 05-29 06-19 07-04 09-04 11-23 12-25",
	}
	closed, known := holidays[jst.Year()]
	if !known || jst.Weekday() == time.Saturday || jst.Weekday() == time.Sunday || strings.Contains(closed, jst.Format("01-02")) {
		return time.Time{}
	}
	return time.Date(jst.Year(), jst.Month(), jst.Day(), 9, 30, 0, 0, ny)
}
