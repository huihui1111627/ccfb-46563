package sim

import "math/rand"

// 告警类型。
const (
	AlarmDown      = "down"      // 连续性丢失（失联）
	AlarmDegraded  = "degraded"  // 丢包率超阈值但仍通（劣化）
	AlarmRDI       = "rdi"       // 收到对端 RDI 远端缺陷指示
	AlarmClear     = "clear"     // 告警恢复
	AlarmLevelDrop = "leveldrop" // 低级别的检测报文被丢弃（配置错误线索）
)

// Alarm 记录一次告警或恢复事件。
type Alarm struct {
	ID       int    `json:"id"`
	Time     int64  `json:"time"`
	Level    int    `json:"level"`
	Domain   string `json:"domain"`
	Device   string `json:"device"`
	MEPID    int    `json:"mepId"`
	Priority int    `json:"priority"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
	Cleared  bool   `json:"cleared"`
	ClearAt  int64  `json:"clearAt"`
}

type alarmKey struct {
	mepID int
	prio  int
	kind  string
}

// BwSnapshot 是一次带宽采样：每个维护域级别在最近一个采样窗口内的速率(bps)。
type BwSnapshot struct {
	Time  int64         `json:"time"`
	Rates map[int]int64 `json:"rates"`
}

// Sim 持有整个模拟网络的全部对象与统计。
type Sim struct {
	Clock   *Clock
	Rng     *rand.Rand
	Devices []*Device
	Links   []*Link
	Domains []*Domain
	Station *Station

	alarmSeq  int
	Alarms    []*Alarm `json:"-"`
	active    map[alarmKey]*Alarm
	bwBytes   map[int]int64 // 各级别累计字节
	bwLast    map[int]int64 // 上次采样时的累计字节
	BwHistory []BwSnapshot  `json:"-"`

	traces      map[uint32]*TraceResult
	loops       map[uint32]*LoopResult
	testSeq     uint32
	activeFault *InjectedFault
}

// NewSim 创建空模拟，随后由 BuildBridge 填充拓扑。
func NewSim(rng *rand.Rand) *Sim {
	s := &Sim{
		Clock:   NewClock(),
		Rng:     rng,
		active:  make(map[alarmKey]*Alarm),
		bwBytes: make(map[int]int64),
		bwLast:  make(map[int]int64),
		traces:  make(map[uint32]*TraceResult),
		loops:   make(map[uint32]*LoopResult),
	}
	return s
}

// countBytes 在链路每成功转发一帧时累计该级别带宽。
func (s *Sim) countBytes(level int) {
	s.bwBytes[level] += FrameSize
}

// raiseAlarm 产生一条边沿告警；同一 (MEP,优先级,类型) 未恢复前不重复产生。
func (s *Sim) raiseAlarm(mep *MEP, prio int, kind, detail string) {
	k := alarmKey{mep.ID, prio, kind}
	if _, ok := s.active[k]; ok {
		return
	}
	s.alarmSeq++
	a := &Alarm{
		ID:       s.alarmSeq,
		Time:     s.Clock.Now(),
		Level:    mep.Domain.Level,
		Domain:   mep.Domain.Name,
		Device:   mep.Device.Name,
		MEPID:    mep.ID,
		Priority: prio,
		Kind:     kind,
		Detail:   detail,
	}
	s.Alarms = append(s.Alarms, a)
	s.active[k] = a
}

// clearAlarm 恢复一条活动告警，并追加一条 clear 事件。
func (s *Sim) clearAlarm(mep *MEP, prio int, kind string) {
	k := alarmKey{mep.ID, prio, kind}
	a, ok := s.active[k]
	if !ok {
		return
	}
	a.Cleared = true
	a.ClearAt = s.Clock.Now()
	delete(s.active, k)
	s.alarmSeq++
	s.Alarms = append(s.Alarms, &Alarm{
		ID:       s.alarmSeq,
		Time:     s.Clock.Now(),
		Level:    a.Level,
		Domain:   a.Domain,
		Device:   a.Device,
		MEPID:    mep.ID,
		Priority: prio,
		Kind:     AlarmClear,
		Detail:   kind + " 恢复",
	})
}

// Start 启动周期性任务：各 MEP 的 CCM 收发、带宽采样。
func (s *Sim) Start() {
	for _, d := range s.Domains {
		for _, m := range d.MEPs {
			m.start()
		}
	}
	// 每 500 逻辑毫秒采样一次各级别带宽。
	s.Clock.Every(500, s.sampleBandwidth)
}

func (s *Sim) sampleBandwidth() {
	snap := BwSnapshot{Time: s.Clock.Now(), Rates: make(map[int]int64)}
	for lvl, total := range s.bwBytes {
		last := s.bwLast[lvl]
		// 500ms 窗口：bps = 字节差 * 8 / 0.5s
		snap.Rates[lvl] = (total - last) * 8 * 2
		s.bwLast[lvl] = total
	}
	s.BwHistory = append(s.BwHistory, snap)
	if len(s.BwHistory) > 120 {
		s.BwHistory = s.BwHistory[1:]
	}
}

// TraceResult 按 ID 取追踪结果（自测/API 用）。
func (s *Sim) TraceResult(id uint32) *TraceResult { return s.traces[id] }

// LoopResult 按 ID 取环回结果（自测/API 用）。
func (s *Sim) LoopResult(id uint32) *LoopResult { return s.loops[id] }

// LinkByName 按名称查找链路。
func (s *Sim) LinkByName(name string) *Link {
	for _, lk := range s.Links {
		if lk.Name == name {
			return lk
		}
	}
	return nil
}

// DomainsByLevel 返回某级别的全部维护域。
func (s *Sim) DomainsByLevel(level int) []*Domain {
	var out []*Domain
	for _, d := range s.Domains {
		if d.Level == level {
			out = append(out, d)
		}
	}
	return out
}

// AlarmCountByLevel 统计某级别当前累计的非恢复告警条数。
func (s *Sim) AlarmCountByLevel(level int) int {
	n := 0
	for _, a := range s.Alarms {
		if a.Level == level && a.Kind != AlarmClear {
			n++
		}
	}
	return n
}

// AllAlarms 返回全部告警事件（含 clear）。
func (s *Sim) AllAlarms() []*Alarm { return s.Alarms }
