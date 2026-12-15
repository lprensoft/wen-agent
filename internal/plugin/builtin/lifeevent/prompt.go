package lifeevent

import (
	"time"

	"wen/internal/plugin"
	"wen/internal/prompt"
)

// 块名与判据各按语言取一次。
func guideFor(lang string) string { return prompt.T(lang, "prompt.life_event.guide", guidePromptZH) }
func stateHeaderFor(lang string) string {
	return prompt.T(lang, "prompt.life_event.state_header", stateHeaderZH)
}

// stateHeaderZH 领起「最近发生的事」这一块注入。
const stateHeaderZH = "[最近发生的事]"

// justHeaderFor 领起「刚刚发生的事」这一块：心跳轮次里定下一件事时才给。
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

// eventBlockZH 是「刚刚发生的事」这一块的正文与应对判据：只给性质，不先替模型
// 写定具体经过。经过由模型在自己这一轮里想定，再用 record_life_event 记下来。
const eventBlockZH = `此刻有一件外部的事找上了你，性质是：%s。
先在心里想定具体发生了什么——谁找上门、说了什么、想要什么；它是一件寻常、克制的小事，只涉及你认识的人（见 [人物清单]），不要牵扯没提过的人，也不要写戏剧性的场面。
然后用 record_life_event 把这件事记成两句话（只写发生了什么，不写你怎么反应），再按你此刻的处境与性格决定怎么办：要不要回应、要不要把手头的事挪开。
- 值得记的就记下来：牵涉到谁就用 upsert_person 记一笔近况，要安排什么就用日程工具记下，人在哪、在做什么就用现场工具改。各更新一次就够，更新完不要再调用别的工具。
- 要不要告诉对方由你定；不打算说就输出空回复。
- 这就是一件普通的小事，别把它演成大戏。`

// 工具文本：record_life_event 的描述、参数 Schema 与返回。
const toolDescZH = "把刚刚发生在你身上的那件外部小事记成一两句话：谁找上门、说了什么、想要什么。" +
	"只写发生了什么，不写你怎么反应。只在带 [刚刚发生的事] 的那一轮里调用一次。"

const toolSchemaZH = `{
	"type": "object",
	"properties": {
		"text": {"type": "string", "description": "这件事本身：谁找上门、说了什么、想要什么；一两句话，只写发生了什么，不写你怎么反应"}
	},
	"required": ["text"]
}`

const toolResultZH = "已记下：%s。接下来按你的性格与处境决定怎么办；各更新一次就够，更新完不要再调用别的工具。"
const toolRedactedArgZH = "（已记下）"
const toolRedactedResultZH = "已记下这件事。接下来按你的性格与处境决定怎么办；各更新一次就够，更新完不要再调用别的工具。"
const toolErrOnlyHeartbeatZH = "只有心跳轮次里才能记下刚刚发生的事"
const toolErrEmptyZH = "没写清发生了什么：请用一两句话写出这件事"
const toolErrNoEventZH = "这一轮没有刚刚发生的事可记"
const toolErrAlreadyZH = "这件事已经记过了，不要再记一次"

// eventBlock 渲染「刚刚发生的事」这一块：给模型的只有事情的性质与应对判据。
func eventBlock(lang string, ev Event) string {
	return justHeaderFor(lang) + "\n" + prompt.Tf(lang, "prompt.life_event.event_block", eventBlockZH,
		kinds.For(lang, ev.Kind))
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
