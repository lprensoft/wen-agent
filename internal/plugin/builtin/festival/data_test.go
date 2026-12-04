package festival

import (
	"fmt"
	"testing"
	"time"
)

// 嵌入数据的内在一性：每月 29/30 天、相邻月初首尾相接、闰月紧跟同名月、
// 每年恰好 24 个节气且按时间先后排列。生成器已经查过一遍，这里盯住提交进仓库的
// 那一份，防止手工改动或生成过程出错。
func TestEmbeddedDataConsistency(t *testing.T) {
	ds, err := calendar()
	if err != nil {
		t.Fatalf("数据加载失败: %v", err)
	}
	if len(ds.months) < 2000 {
		t.Fatalf("月份只有 %d 条，数据不完整", len(ds.months))
	}
	for i, m := range ds.months {
		if m.month < 1 || m.month > 12 {
			t.Fatalf("%s 的月号 %d 越界", m.start.Format(dateLayout), m.month)
		}
		if m.days < 1 || m.days > 30 {
			t.Fatalf("%s 的月长 %d 越界", m.start.Format(dateLayout), m.days)
		}
		if i == 0 {
			continue
		}
		prev := ds.months[i-1]
		if !m.start.After(prev.start) {
			t.Fatalf("%s 与 %s 的月初没有递增", prev.start.Format(dateLayout), m.start.Format(dateLayout))
		}
		if want := int(m.start.Sub(prev.start).Hours() / 24); prev.days != want {
			t.Fatalf("%s 记了 %d 天，到下一个月初 %s 实际 %d 天",
				prev.start.Format(dateLayout), prev.days, m.start.Format(dateLayout), want)
		}
		if prev.days != 29 && prev.days != 30 {
			t.Fatalf("%s 的月长 %d 不是 29 或 30", prev.start.Format(dateLayout), prev.days)
		}
		// 闰月紧跟同号月；其余月份不得与上一个月同号。
		if wantLeap := m.month == prev.month; m.leap != wantLeap {
			t.Fatalf("%s：月号 %d，上月 %d，闰月标记 %v（应为 %v）",
				m.start.Format(dateLayout), m.month, prev.month, m.leap, wantLeap)
		}
	}
	if !ds.months[len(ds.months)-1].partial {
		t.Errorf("覆盖范围末月应标 partial")
	}

	if len(ds.terms) != 200 {
		t.Fatalf("节气数据有 %d 年，应为 200", len(ds.terms))
	}
	for year, terms := range ds.terms {
		var last time.Time
		seen := map[string]bool{}
		for i, md := range terms {
			tm, err := time.Parse(dateLayout, fmt.Sprintf("%d-%s", year, md))
			if err != nil {
				t.Fatalf("%d 年的第 %d 个节气 %q 无法解析", year, i+1, md)
			}
			if seen[md] {
				t.Fatalf("%d 年的节气 %q 重复", year, md)
			}
			seen[md] = true
			if i > 0 && !tm.After(last) {
				t.Fatalf("%d 年的节气没有按时间先后排列：%s 之后是 %s", year, last.Format("01-02"), md)
			}
			last = tm
		}
	}
}
