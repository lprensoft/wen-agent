package festival

// 节日、节气与农历日期的名称。
//
// 全部按项目的提示词约定写成 (键, 中文) 的字面量，经 prompt.Piece / prompt.Enum
// 取用：声明处看得见中文，覆盖检查扫得到键，英文语言包只管译文。中文是规范形式，
// 各处比对都按中文这一份来。

import (
	"wen/internal/prompt"
)

// 24 节气的规范名，顺序与 data/calendar.json 里每年的 24 项一一对应
// （公历年内按时间先后）。
var termNamesZH = [24]string{
	"小寒", "大寒", "立春", "雨水", "惊蛰", "春分",
	"清明", "谷雨", "立夏", "小满", "芒种", "夏至",
	"小暑", "大暑", "立秋", "处暑", "白露", "秋分",
	"寒露", "霜降", "立冬", "小雪", "大雪", "冬至",
}

// terms 把节气规范名译成界面语言。声明处是一串 (键, 中文) 字面量。
var terms = prompt.NewEnum(
	prompt.Text("prompt.festival.term.xiaohan", "小寒"),
	prompt.Text("prompt.festival.term.dahan", "大寒"),
	prompt.Text("prompt.festival.term.lichun", "立春"),
	prompt.Text("prompt.festival.term.yushui", "雨水"),
	prompt.Text("prompt.festival.term.jingzhe", "惊蛰"),
	prompt.Text("prompt.festival.term.chunfen", "春分"),
	prompt.Text("prompt.festival.term.qingming", "清明"),
	prompt.Text("prompt.festival.term.guyu", "谷雨"),
	prompt.Text("prompt.festival.term.lixia", "立夏"),
	prompt.Text("prompt.festival.term.xiaoman", "小满"),
	prompt.Text("prompt.festival.term.mangzhong", "芒种"),
	prompt.Text("prompt.festival.term.xiazhi", "夏至"),
	prompt.Text("prompt.festival.term.xiaoshu", "小暑"),
	prompt.Text("prompt.festival.term.dashu", "大暑"),
	prompt.Text("prompt.festival.term.liqiu", "立秋"),
	prompt.Text("prompt.festival.term.chushu", "处暑"),
	prompt.Text("prompt.festival.term.bailu", "白露"),
	prompt.Text("prompt.festival.term.qiufen", "秋分"),
	prompt.Text("prompt.festival.term.hanlu", "寒露"),
	prompt.Text("prompt.festival.term.shuangjiang", "霜降"),
	prompt.Text("prompt.festival.term.lidong", "立冬"),
	prompt.Text("prompt.festival.term.xiaoxue", "小雪"),
	prompt.Text("prompt.festival.term.daxue", "大雪"),
	prompt.Text("prompt.festival.term.dongzhi", "冬至"),
)

// 节日规范名。清明节只作为节气出现，不在这里重复。
const (
	festSpring     = "春节"
	festLantern    = "元宵"
	festLongtaitou = "龙抬头"
	festDragonBoat = "端午"
	festQixi       = "七夕"
	festMidAutumn  = "中秋"
	festChongyang  = "重阳"
	festLaba       = "腊八"
	festEve        = "除夕"

	festNewYear     = "元旦"
	festValentine   = "情人节"
	festWomensDay   = "妇女节"
	festArborDay    = "植树节"
	festLabourDay   = "劳动节"
	festYouthDay    = "青年节"
	festChildrenDay = "儿童节"
	festPartyDay    = "建党节"
	festArmyDay     = "建军节"
	festTeachersDay = "教师节"
	festNationalDay = "国庆节"

	festMothersDay = "母亲节"
	festFathersDay = "父亲节"
)

var festivals = prompt.NewEnum(
	prompt.Text("prompt.festival.name.spring", festSpring),
	prompt.Text("prompt.festival.name.lantern", festLantern),
	prompt.Text("prompt.festival.name.longtaitou", festLongtaitou),
	prompt.Text("prompt.festival.name.dragonboat", festDragonBoat),
	prompt.Text("prompt.festival.name.qixi", festQixi),
	prompt.Text("prompt.festival.name.midautumn", festMidAutumn),
	prompt.Text("prompt.festival.name.chongyang", festChongyang),
	prompt.Text("prompt.festival.name.laba", festLaba),
	prompt.Text("prompt.festival.name.eve", festEve),
	prompt.Text("prompt.festival.name.newyear", festNewYear),
	prompt.Text("prompt.festival.name.valentine", festValentine),
	prompt.Text("prompt.festival.name.womensday", festWomensDay),
	prompt.Text("prompt.festival.name.arborday", festArborDay),
	prompt.Text("prompt.festival.name.labourday", festLabourDay),
	prompt.Text("prompt.festival.name.youthday", festYouthDay),
	prompt.Text("prompt.festival.name.childrenday", festChildrenDay),
	prompt.Text("prompt.festival.name.partyday", festPartyDay),
	prompt.Text("prompt.festival.name.armyday", festArmyDay),
	prompt.Text("prompt.festival.name.teachersday", festTeachersDay),
	prompt.Text("prompt.festival.name.nationalday", festNationalDay),
	prompt.Text("prompt.festival.name.mothersday", festMothersDay),
	prompt.Text("prompt.festival.name.fathersday", festFathersDay),
)

// lunarMonths 与 lunarDays 是农历月名与日名。中文按传统写法（正月、冬月、腊月、
// 廿一……），英文用序数。
var lunarMonths = [12]prompt.Piece{
	prompt.Text("prompt.festival.month.1", "正月"),
	prompt.Text("prompt.festival.month.2", "二月"),
	prompt.Text("prompt.festival.month.3", "三月"),
	prompt.Text("prompt.festival.month.4", "四月"),
	prompt.Text("prompt.festival.month.5", "五月"),
	prompt.Text("prompt.festival.month.6", "六月"),
	prompt.Text("prompt.festival.month.7", "七月"),
	prompt.Text("prompt.festival.month.8", "八月"),
	prompt.Text("prompt.festival.month.9", "九月"),
	prompt.Text("prompt.festival.month.10", "十月"),
	prompt.Text("prompt.festival.month.11", "冬月"),
	prompt.Text("prompt.festival.month.12", "腊月"),
}

var lunarDays = [30]prompt.Piece{
	prompt.Text("prompt.festival.day.1", "初一"),
	prompt.Text("prompt.festival.day.2", "初二"),
	prompt.Text("prompt.festival.day.3", "初三"),
	prompt.Text("prompt.festival.day.4", "初四"),
	prompt.Text("prompt.festival.day.5", "初五"),
	prompt.Text("prompt.festival.day.6", "初六"),
	prompt.Text("prompt.festival.day.7", "初七"),
	prompt.Text("prompt.festival.day.8", "初八"),
	prompt.Text("prompt.festival.day.9", "初九"),
	prompt.Text("prompt.festival.day.10", "初十"),
	prompt.Text("prompt.festival.day.11", "十一"),
	prompt.Text("prompt.festival.day.12", "十二"),
	prompt.Text("prompt.festival.day.13", "十三"),
	prompt.Text("prompt.festival.day.14", "十四"),
	prompt.Text("prompt.festival.day.15", "十五"),
	prompt.Text("prompt.festival.day.16", "十六"),
	prompt.Text("prompt.festival.day.17", "十七"),
	prompt.Text("prompt.festival.day.18", "十八"),
	prompt.Text("prompt.festival.day.19", "十九"),
	prompt.Text("prompt.festival.day.20", "二十"),
	prompt.Text("prompt.festival.day.21", "廿一"),
	prompt.Text("prompt.festival.day.22", "廿二"),
	prompt.Text("prompt.festival.day.23", "廿三"),
	prompt.Text("prompt.festival.day.24", "廿四"),
	prompt.Text("prompt.festival.day.25", "廿五"),
	prompt.Text("prompt.festival.day.26", "廿六"),
	prompt.Text("prompt.festival.day.27", "廿七"),
	prompt.Text("prompt.festival.day.28", "廿八"),
	prompt.Text("prompt.festival.day.29", "廿九"),
	prompt.Text("prompt.festival.day.30", "三十"),
}

// termName 把节气规范名译成 lang。
func termName(lang, zh string) string { return terms.For(lang, zh) }

// festivalName 把节日规范名译成 lang。
func festivalName(lang, zh string) string { return festivals.For(lang, zh) }

// lunarText 渲染农历月日，如「八月十五」「闰六月廿三」。调用方按自己的句式加
// 「农历」二字（英文的句式不需要那个前缀）。
func lunarText(lang string, ld lunarDate) string {
	month := lunarMonths[ld.month-1].For(lang)
	if ld.leap {
		month = prompt.Tf(lang, "prompt.festival.lunar.leap", "闰%s", month)
	}
	day := lunarDays[ld.day-1].For(lang)
	return prompt.Tf(lang, "prompt.festival.lunar.date", "%s%s", month, day)
}
