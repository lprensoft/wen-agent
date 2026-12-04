package festival

// 某一天有哪些公共节日与节气。农历日期本身由 data.go 换算，这里只认节日。
//
// 判据刻意保守：南北日期不同的、地域差异大的（中元、小年、感恩节）一律不做，
// 宁可少一句也不说错。清明是节气，由节气那边给，此处不重复。

import (
	"time"
)

// dayEvent 是一天的节日事实。festival 与 term 都是规范名（中文），空串表示没有。
type dayEvent struct {
	lunar    lunarDate
	hasLunar bool
	term     string
	festival string
}

// lunarFestivals 是农历固定日期的节日，键为（月，日），只认非闰月。
var lunarFestivals = map[[2]int]string{
	{1, 1}:  festSpring,
	{1, 15}: festLantern,
	{2, 2}:  festLongtaitou,
	{5, 5}:  festDragonBoat,
	{7, 7}:  festQixi,
	{8, 15}: festMidAutumn,
	{9, 9}:  festChongyang,
	{12, 8}: festLaba,
}

// solarFestivals 是公历固定日期的节日，键为「月-日」。
var solarFestivals = map[string]string{
	"01-01": festNewYear,
	"02-14": festValentine,
	"03-08": festWomensDay,
	"03-12": festArborDay,
	"05-01": festLabourDay,
	"05-04": festYouthDay,
	"06-01": festChildrenDay,
	"07-01": festPartyDay,
	"08-01": festArmyDay,
	"09-10": festTeachersDay,
	"10-01": festNationalDay,
}

// eventsOn 汇总某一天的农历日期、节气与节日。越界时返回零值与 false。
func (ds *dataset) eventsOn(date time.Time) (dayEvent, bool) {
	if !ds.inRange(date) {
		return dayEvent{}, false
	}
	ev := dayEvent{}
	ev.lunar, ev.hasLunar = ds.lookupLunar(date)
	ev.term = ds.lookupTerm(date)
	ev.festival = ds.festivalOn(date, ev)
	return ev, true
}

// festivalOn 判断公历与农历上的节日。除夕是腊月最后一天，要靠本月天数判。
func (ds *dataset) festivalOn(date time.Time, ev dayEvent) string {
	d := dateOnly(date)
	if name, ok := solarFestivals[d.Format("01-02")]; ok {
		return name
	}
	if isNthSunday(d, time.May, 2) {
		return festMothersDay
	}
	if isNthSunday(d, time.June, 3) {
		return festFathersDay
	}
	if !ev.hasLunar || ev.lunar.leap {
		return ""
	}
	if name, ok := lunarFestivals[[2]int{ev.lunar.month, ev.lunar.day}]; ok {
		return name
	}
	if ev.lunar.month == 12 && ev.lunar.day == ev.lunar.monthDays && !ev.lunar.partial {
		return festEve
	}
	return ""
}

// isNthSunday 判断 d 是否落在某年某月的第 n 个星期日。
func isNthSunday(d time.Time, month time.Month, n int) bool {
	if d.Month() != month || d.Weekday() != time.Sunday {
		return false
	}
	return (d.Day()-1)/7+1 == n
}

// hasEvent 报告这一天是否有节日或节气。
func (ev dayEvent) hasEvent() bool { return ev.term != "" || ev.festival != "" }
