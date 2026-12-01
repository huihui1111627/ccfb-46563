package sim

// 管理站：从一个 MEP 发起追踪（LTM）和环回（LBM），
// 收集 LTR/LBR 应答，计算逐跳路径、往返时间与断点推断。

import "sort"

// TraceHop 追踪结果中的一跳。
type TraceHop struct {
	Order    int    `json:"order"`
	Device   string `json:"device"`
	InPort   string `json:"inPort"`
	Distance int    `json:"distance"` // 距源端点的跳数
	OK       bool   `json:"ok"`
}

// TraceResult 一次追踪请求的完整结果。
type TraceResult struct {
	ID       uint32     `json:"id"`
	Level    int        `json:"level"`
	SourceID int        `json:"sourceId"`
	TargetID int        `json:"targetId"`
	StartAt  int64      `json:"startAt"`
	Deadline int64      `json:"deadline"`
	Done     bool       `json:"done"`
	Hops     []TraceHop `json:"hops"`
	// 推断出的故障段（定位结果）。
	BreakLink string `json:"breakLink"`
	BreakFrom string `json:"breakFrom"`
	BreakTo   string `json:"breakTo"`
	BreakPort string `json:"breakPort"`
	Note      string `json:"note"`
	ttlSeen   map[string]int
}

// LoopTarget 批量环回中单个目标的结果。
type LoopTarget struct {
	TargetID int    `json:"targetId"`
	Device   string `json:"device"`
	Reached  bool   `json:"reached"`
	RTT      int64  `json:"rtt"` // 往返时间，逻辑毫秒；未达成为 -1
	TimedOut bool   `json:"timedOut"`
}

// LoopResult 一次（批量）环回的结果。
type LoopResult struct {
	ID       uint32       `json:"id"`
	Level    int          `json:"level"`
	SourceID int          `json:"sourceId"`
	Priority int          `json:"priority"`
	StartAt  int64        `json:"startAt"`
	Deadline int64        `json:"deadline"`
	Done     bool         `json:"done"`
	Targets  []LoopTarget `json:"targets"`
}

// Station 管理站，挂在某台设备的一个端口上。
type Station struct {
	Name       string
	MAC        string
	Device     *Device
	AttachPort int
	sim        *Sim
}

func (st *Station) receive(f *Frame) {
	switch f.Type {
	case FrameLTR:
		st.collectLTR(f)
	case FrameLBR:
		st.collectLBR(f)
	}
}

// Trace 从源 MEP 向目标 MEP 发追踪请求，返回请求 ID。
// 结果在 deadline（逻辑时间）由调度器自动收口。
func (s *Sim) Trace(level, sourceID, targetID int) *TraceResult {
	s.testSeq++
	id := s.testSeq
	src := s.findMEP(level, sourceID)
	deadline := s.Clock.Now() + 1000
	r := &TraceResult{
		ID: id, Level: level, SourceID: sourceID, TargetID: targetID,
		StartAt: s.Clock.Now(), Deadline: deadline,
		ttlSeen: make(map[string]int),
	}
	// 源端点自身记为距离 0 的第一跳。
	r.ttlSeen[src.Device.Name] = 0
	s.traces[id] = r

	ltm := &Frame{
		Type: FrameLTM, Level: level, Priority: 7,
		Seq: id, SrcMAC: s.Station.MAC, DstMAC: s.Station.MAC,
		SenderID: sourceID, TargetID: targetID, TraceID: id,
		TTL: 64, SentAt: s.Clock.Now(),
	}
	// 从源 MEP 所在设备的 MEP 端口注入。
	src.Device.forward(src.Device.Ports[src.Port], ltm)
	s.Clock.After(deadline-s.Clock.Now(), func() { s.finishTrace(id) })
	return r
}

func (st *Station) collectLTR(f *Frame) {
	s := st.sim
	r, ok := s.traces[f.TraceID]
	if !ok || r.Done {
		return
	}
	r.ttlSeen[f.HopName] = 64 - f.TTL
}

// finishTrace 收口一次追踪：排序跳点、推断故障段。
func (s *Sim) finishTrace(id uint32) {
	r := s.traces[id]
	if r.Done {
		return
	}
	r.Done = true
	type hd struct {
		name string
		port string
		dist int
	}
	var list []hd
	for name, dist := range r.ttlSeen {
		list = append(list, hd{name: name, dist: dist})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].dist != list[j].dist {
			return list[i].dist < list[j].dist
		}
		return list[i].name < list[j].name
	})
	for i, x := range list {
		r.Hops = append(r.Hops, TraceHop{
			Order: i + 1, Device: x.name, Distance: x.dist, OK: true,
			InPort: s.inPortOf(x.name),
		})
	}
	s.inferBreak(r)
}

// inferBreak 根据缺失跳点推断断在哪条链路/哪两个端口之间。
func (s *Sim) inferBreak(r *TraceResult) {
	src := s.findMEP(r.Level, r.SourceID)
	tgt := s.findMEP(r.Level, r.TargetID)
	srcIdx := src.Device.Index
	tgtIdx := tgt.Device.Index
	lo, hi := srcIdx, tgtIdx
	if lo > hi {
		lo, hi = hi, lo
	}
	seen := make(map[int]bool)
	for _, h := range r.Hops {
		if d := s.deviceByName(h.Device); d != nil {
			seen[d.Index] = true
		}
	}
	// 找源到目标之间第一个没回报的设备。
	var missing int = -1
	for i := lo; i <= hi; i++ {
		if !seen[i] {
			missing = i
			break
		}
	}
	if missing == -1 {
		r.Note = "路径完整，目标可达"
		return
	}
	// 故障段在 missing 与 missing-1（或 missing+1，取已回报的相邻设备）之间。
	var aIdx, bIdx int
	if seen[missing-1] {
		aIdx, bIdx = missing-1, missing
	} else {
		aIdx, bIdx = missing, missing+1
	}
	if lk := s.linkBetween(aIdx, bIdx); lk != nil {
		r.BreakLink = lk.Name
		r.BreakFrom = lk.A.Name
		r.BreakTo = lk.B.Name
		r.BreakPort = lk.A.Ports[lk.APort].Name + " <-> " + lk.B.Ports[lk.BPort].Name
		r.Note = "追踪在 " + lk.A.Name + " 与 " + lk.B.Name + " 之间中断，故障定位到该链路端口"
	}
}

// Loop 从源 MEP 向一组目标 MEP 发批量环回，一次请求测全部往返。
func (s *Sim) Loop(level, sourceID, prio int, targetIDs []int) *LoopResult {
	s.testSeq++
	id := s.testSeq
	src := s.findMEP(level, sourceID)
	deadline := s.Clock.Now() + 1000
	r := &LoopResult{
		ID: id, Level: level, SourceID: sourceID, Priority: prio,
		StartAt: s.Clock.Now(), Deadline: deadline,
	}
	for _, tid := range targetIDs {
		t := s.findMEP(level, tid)
		r.Targets = append(r.Targets, LoopTarget{
			TargetID: tid, Device: t.Device.Name, RTT: -1,
		})
		lbm := &Frame{
			Type: FrameLBM, Level: level, Priority: prio,
			Seq: id*100 + uint32(tid), SrcMAC: s.Station.MAC, DstMAC: t.MAC,
			SenderID: sourceID, TargetID: tid, TraceID: id,
			SentAt: s.Clock.Now(),
		}
		src.Device.forward(src.Device.Ports[src.Port], lbm)
	}
	s.loops[id] = r
	s.Clock.After(deadline-s.Clock.Now(), func() { s.finishLoop(id) })
	return r
}

func (st *Station) collectLBR(f *Frame) {
	s := st.sim
	r, ok := s.loops[f.TraceID]
	if !ok || r.Done {
		return
	}
	rtt := s.Clock.Now() - f.SentAt
	for i := range r.Targets {
		if r.Targets[i].TargetID == f.SenderID {
			r.Targets[i].Reached = true
			r.Targets[i].RTT = rtt
		}
	}
}

func (s *Sim) finishLoop(id uint32) {
	r := s.loops[id]
	if r.Done {
		return
	}
	r.Done = true
	for i := range r.Targets {
		if !r.Targets[i].Reached {
			r.Targets[i].TimedOut = true
		}
	}
	// 网页要求按往返时间排序（未达成的排最后）。
	sortLoopTargets(r.Targets)
}
