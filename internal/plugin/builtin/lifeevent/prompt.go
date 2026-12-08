package lifeevent

import (
	"context"
	"strings"
	"time"

	"wen/internal/plugin"
	"wen/internal/prompt"
)

// 四段块名与判据各按语言取一次。
func guideFor(lang string) string { return prompt.T(lang, "prompt.life_event.guide", guidePromptZH) }
func stateHeaderFor(lang string) string {
	return prompt.T(lang, "prompt.life_event.state_header", stateHeaderZH)
}

// stateHeaderZH 领起「最近发生的事」这一块注入。
const stateHeaderZH = "[最近发生的事]"

// justHeaderFor 领起「刚刚发生的事」这一块：正是在投递的那一轮才给。
func justHeaderFor(lang string) string {
	return prompt.T(lang, "prompt.life_event.just_header", justHeaderZH)
}

// justHeaderZH 是「刚刚发生的事」的块名。
const justHeaderZH = "[刚刚发生的事]"

// guidePromptZH 是静态判据：这类事是什么、怎么对待。
//
// 它只说「这类事会找上门」，不列具体情形——具体情形由事件本身带来，列在这里
// 只会让模型照着单子演。
const guidePromptZH = `[生活里会发生的事]
你的一天不是只有你自己排的那些事。有时朋友会主动找你，有时家里会来电话，有时同事
临时叫你出去吃饭，有时是很久没联系的人忽然冒头。这些事没有人通知你——是它们自己
找上门的。
- 遇到这样的事，按你自己的性格与当时的处境决定要不要管、要不要回。它不是任务，也
  不必被完成。
- 值得记的就记下来：牵涉到谁就用 upsert_person 记一笔近况，需要安排就用日程工具记
  下，人在哪、在做什么就用现场工具改。
- 别把它演成大戏：多数时候它就是一件普通的小事。`

// auxPromptZH 是辅助调用的输入：模型据此决定「到底发生了什么」。
//
// 这条提示词是**唯一**的上下文——辅助调用不带系统提示词，也不带工具，所以角色
// 是谁、她正在做什么，模型一概不知道。它只负责写出一件寻常的小事，具体的应对
// 留给后面那次带人设的轮次。
const auxPromptZH = `你在替一个人安排她一天里的一件小事。现在是 %s，%s。
这件事的性质是：%s。她认识的人：%s。
用两句话写清：谁找上门、说了什么、想要什么。只写发生了什么，别写她该怎么反应。
要寻常、克制，像真会碰上的一件小事；别写戏剧性的场面，也别牵扯她没提过的人。
只输出这两句话，不要解释。`

// deliveryInputZH 是事件轮次的输入：一句话，指去本轮状态里那块正文。
//
// 人格对不上时本轮状态里没有 [刚刚发生的事]，模型据此什么都不做——空回复、不调工具。
const deliveryInputZH = `（若本轮状态里有 [刚刚发生的事]，按那里写的应对；若没有，就输出空回复，不要调用任何工具，也不用对对方说话。）`

// eventBlockZH 是「刚刚发生的事」这一块的正文与应对判据。
const eventBlockZH = `刚才落到你身上的是：%s
%s
按你此刻的处境与性格决定怎么办：要不要回应、要不要把手头的事挪开。
- 值得记的就记下来：牵涉到谁就用 upsert_person 记一笔近况（她认识的人见 [人物清单]），要安排什么就用日程工具记下，人在哪、在做什么就用现场工具改。各更新一次就够，更新完不要再调用别的工具。
- 要不要告诉对方由你定；不打算说就输出空回复。
- 这就是一件普通的小事，别把它演成大戏。`

// weekdaysZH 是七个星期名，一行一个，从周日排起。整表一个键：七个键要靠拼串
// 取用，而拼出来的键静态扫不到，覆盖检查就看不见它们。
const weekdaysZH = "周日\n周一\n周二\n周三\n周四\n周五\n周六"

// weekdayName 取星期几的说法。
func weekdayName(lang string, t time.Time) string {
	names := strings.Split(prompt.T(lang, "prompt.life_event.weekdays", weekdaysZH), "\n")
	if len(names) != 7 {
		names = strings.Split(weekdaysZH, "\n") // 译文行数不对就退回中文，别越界
	}
	return names[int(t.Weekday())]
}

// auxPrompt 填好辅助调用的输入：时刻、星期、性质与人物清单。
func (p *Plugin) auxPrompt(ctx context.Context, lang string, now time.Time, kind string) string {
	names := ""
	if p.lookup != nil {
		list := p.lookup.Names(ctx)
		if len(list) > maxNames {
			list = list[:maxNames]
		}
		if len(list) > 0 {
			names = strings.Join(list, prompt.T(lang, "prompt.life_event.aux.names_sep", "、"))
		}
	}
	if names == "" {
		names = prompt.T(lang, "prompt.life_event.aux.no_people", "（她还没登记过什么人）")
	}
	return prompt.Tf(lang, "prompt.life_event.aux_prompt", auxPromptZH,
		now.Format("15:04"), weekdayName(lang, now), kinds.For(lang, kind), names)
}

// deliveryInput 是事件轮次的输入：一句话，指去本轮状态里那块正文。
//
// 正文本身不在这里：这一轮的人格是开跑之后才裁决出来的，输入里带上正文就等于在
// 裁决之前把别人的事递了出去。人格对不上时本轮状态里没有那块正文，模型据此不动作。
func deliveryInput(lang string) string {
	return prompt.T(lang, "prompt.life_event.delivery_input", deliveryInputZH)
}

// eventBlock 渲染「刚刚发生的事」这一块：正文与应对判据都在这里。
func eventBlock(lang string, ev Event) string {
	body := ev.Text
	if body == "" {
		body = prompt.T(lang, "prompt.life_event.turn.no_detail", "（细节没写出来。）")
	}
	return justHeaderFor(lang) + "\n" + prompt.Tf(lang, "prompt.life_event.event_block", eventBlockZH,
		kinds.For(lang, ev.Kind), body)
}

// recentLines 渲染「最近发生的事」：往回看 recentWindow，只报本轮**可读**域里的，
// 最多 maxInjected 条，新的在前。
//
// 按可读域而不是写入域：共享的事人人都读得到，带标签的人格也读得到它有权读的那
// 几侧（里人格能读两侧）。只认写入域的话，里人格看不见共享的事，表人格也看不见
// 本来读得到的东西。
func recentLines(lang string, events []Event, now time.Time, scope plugin.Scope) []string {
	out := make([]string, 0, maxInjected)
	for i := len(events) - 1; i >= 0 && len(out) < maxInjected; i-- {
		ev := events[i]
		if !scope.CanRead(ev.Domain) {
			continue
		}
		if now.Before(ev.At) || now.Sub(ev.At) > recentWindow {
			continue
		}
		kind := kinds.For(lang, ev.Kind)
		if ev.Text == "" || !scope.CoversRead(ev.Read) {
			out = append(out, prompt.Tf(lang, "prompt.life_event.recent.bare",
				"- %s %s", ev.At.Format("15:04"), kind))
			continue
		}
		out = append(out, prompt.Tf(lang, "prompt.life_event.recent.line",
			"- %s %s：%s", ev.At.Format("15:04"), kind, ev.Text))
	}
	return out
}
