package sim

// 虚拟时钟与确定性事件调度器。
// 整个模拟使用逻辑时间，事件按 (触发时刻, 序列号) 排序，
// 固定随机种子下，每次运行结果完全一致，便于自测定位验证。

import "sort"

// Event 是调度器里的一个定时事件。
type Event struct {
	at     int64
	period int64 // >0 表示周期事件
	seq    int64
	fn     func()
}

// Clock 维护当前逻辑时间（毫秒）和待执行事件。
type Clock struct {
	now     int64
	events  []*Event
	nextSeq int64
	stopped bool
}

// NewClock 创建一个从 0 时刻开始的虚拟时钟。
func NewClock() *Clock { return &Clock{} }

// Now 返回当前逻辑时间，单位毫秒。
func (c *Clock) Now() int64 { return c.now }

// After 在延迟 delayMs 毫秒后执行一次 fn。
func (c *Clock) After(delayMs int64, fn func()) *Event {
	if delayMs < 0 {
		delayMs = 0
	}
	e := &Event{at: c.now + delayMs, seq: c.nextSeq, fn: fn}
	c.nextSeq++
	c.push(e)
	return e
}

// Every 每隔 periodMs 毫秒周期性执行 fn，返回事件句柄可用于取消。
func (c *Clock) Every(periodMs int64, fn func()) *Event {
	e := &Event{
		at:     c.now + periodMs,
		period: periodMs,
		seq:    c.nextSeq,
		fn:     fn,
	}
	c.nextSeq++
	c.push(e)
	return e
}

// Cancel 取消一个尚未执行的事件。
func (c *Clock) Cancel(e *Event) {
	if e == nil {
		return
	}
	for i, ev := range c.events {
		if ev == e {
			c.events = append(c.events[:i], c.events[i+1:]...)
			return
		}
	}
}

func (c *Clock) push(e *Event) { c.events = append(c.events, e) }

// Run 推进时钟直到 maxTime 或没有更多事件。
func (c *Clock) Run(maxTime int64) {
	for len(c.events) > 0 && !c.stopped {
		sort.SliceStable(c.events, func(i, j int) bool {
			if c.events[i].at != c.events[j].at {
				return c.events[i].at < c.events[j].at
			}
			return c.events[i].seq < c.events[j].seq
		})
		e := c.events[0]
		c.events = c.events[1:]
		if e.at > maxTime {
			c.now = maxTime
			return
		}
		c.now = e.at
		fn := e.fn
		if e.period > 0 {
			e.at += e.period
			c.push(e)
		}
		fn()
	}
	c.now = maxTime
}

// Stop 停止调度循环。
func (c *Clock) Stop() { c.stopped = true }
