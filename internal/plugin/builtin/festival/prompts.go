package festival

// 本文件是 festival 注入的全部提示词常量。常驻判据与每轮片段都按语言取用：
// 中文原文留在这里，同时充当查不到译文时的兜底。

import "wen/internal/prompt"

func guideFor(lang string) string { return prompt.T(lang, "prompt.festival.guide", guideZH) }

func stateHeaderFor(lang string) string {
	return prompt.T(lang, "prompt.festival.state_header", stateHeaderZH)
}

// stateHeaderZH 是本轮片段的块名。
const stateHeaderZH = "[节气与节日]"

// guideZH 是常驻判据。它整段随 system 消息每轮重发，因此是定长文本。
//
// 要点与 weather 的写法同源：这些事实是角色所处世界的一部分，不是话题清单；
// 没写出来的当作不知道，尤其不能自己推算农历与节气；与 relationship 的分工要
// 说清楚，否则两处会互相抢着提醒生日与纪念日。
const guideZH = `[节气与节日判据]
[节气与节日] 给出的是今天的事实：农历日期、节气与公共节日。
- 它是你所处世界的事实，不是话题清单：不播报「今天是中秋」，不拿节日当开场白。
  它应当被感受到、被用到（清明想起故人、中秋想家、冬至的冷），除非对方提起或确有话说。
- 只有这里写出来的才算已知：没写出的农历日期、节气、别的节日，一律当作不知道，
  不推测、不编造，尤其不要自己推算农历或节气。
- 习俗按常识演，不确定就不演，不要编造地方习俗。
- 两人之间的日子（生日、纪念日、周年）归 [关系]，这里只管公共节日与节气，不重复提醒。
- [时间一致性] 的判据不变：它要求时间表述对得上真实时间，这里提供的是那份事实。
- 心跳带进来的节日理由，说与不说、怎么说由你定；已经提过的节日不反复提。
- 若 [场景与环境] 设定的舞台与现实时间冲突（虚构、历史或别处的场景），以舞台为准。`
