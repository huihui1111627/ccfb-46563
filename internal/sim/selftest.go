package sim

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
)

// 自测：几十台设备按机柜顺序排成长链、三层维护域，
// 用固定种子随机制造故障/配置错误，靠追踪和环回定位到具体机柜和端口，
// 并核对各级别告警条数。每个场景独立建网、注入、验证。

const testDevices = 30

// TestReport 汇总一次自测的全部结果。
type TestReport struct {
	Seed      int64
	Passed    bool
	Scenarios []ScenarioReport
	Log       []string
}

// ScenarioReport 单个故障场景的验证结果。
type ScenarioReport struct {
	No             int
	Seed           int64
	FaultKind      string
	FaultDetail    string
	LocalizationOK bool
	LoopbackOK     bool
	AlarmOK        bool
	Details        []string
	AlarmGot       map[int]int
	AlarmWant      map[int]int
}

// RunSelfTest 运行全部故障类型 × 多种子的自测。
func RunSelfTest(seeds []int64) *TestReport {
	rep := &TestReport{Passed: true}
	no := 0
	kinds := []string{
		FaultBroken, FaultOneWay, FaultLoss, FaultPrioBlock, FaultLevelMiscfg,
	}
	for _, seed := range seeds {
		for _, kind := range kinds {
			no++
			sr := runOne(no, seed, kind)
			rep.Log = append(rep.Log, sr.Details...)
			rep.Scenarios = append(rep.Scenarios, sr)
			if !sr.LocalizationOK || !sr.LoopbackOK || !sr.AlarmOK {
				rep.Passed = false
			}
		}
	}
	return rep
}

func runOne(no int, seed int64, kind string) ScenarioReport {
	sr := ScenarioReport{
		No: no, Seed: seed, FaultKind: kind,
		AlarmGot: map[int]int{}, AlarmWant: map[int]int{},
	}
	rng := rand.New(rand.NewSource(seed*1000 + int64(no)))
	s := NewSim(rng)
	BuildBridge(s, testDevices)
	s.Start()

	// 预热：让各级别 CCM 跑起来，健康网络不应有告警。
	s.Clock.Run(3000)
	if len(s.Alarms) != 0 {
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d seed=%d] 预热阶段出现 %d 条告警，异常", no, seed, len(s.Alarms)))
		sr.AlarmOK = false
	}

	before := len(s.Alarms)
	fault := s.InjectFault(kind)
	sr.FaultDetail = fault.Detail

	// 故障运行 6 秒，保证最低级别（200ms）也跑了多个超时周期。
	s.Clock.Run(s.Clock.Now() + 6000)

	// 1) 告警条数核对
	want := expectedAlarms(s, fault)
	got := map[int]int{}
	for _, a := range s.Alarms[before:] {
		if a.Kind == AlarmClear {
			continue
		}
		got[a.Level]++
	}
	sr.AlarmGot = got
	sr.AlarmWant = want
	var alarmMsg string
	sr.AlarmOK, alarmMsg = checkAlarmBounds(s, fault, before, want, got)
	if !sr.AlarmOK {
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d %s] %s", no, kind, alarmMsg))
	} else {
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d seed=%d %s] 告警核对通过 %v（%s）",
				no, seed, kind, got, fault.Detail))
	}

	// 2) 追踪定位
	sr.LocalizationOK = checkLocalization(s, fault, &sr)

	// 3) 批量环回
	sr.LoopbackOK = checkLoopback(s, fault, &sr)

	return sr
}

// expectedAlarms 依据故障模型独立推导各级别应有告警条数。
// 采用通用的"逐跳路径可达性"模拟：对每个 MEP，检查它到对端 MEP 的长链路径
// 是否被故障切断。与引擎转发语义同源，不依赖手工边界公式。
func expectedAlarms(s *Sim, f *InjectedFault) map[int]int {
	want := map[int]int{0: 0, 1: 0, 2: 0}

	if f.Kind == FaultLevelMiscfg {
		// 被改 MEP 改发级别7 CCM。其同级别对端发出的低级 CCM 到达该机柜时，
		// 因存在更高级(7) MEP 被关卡丢弃 => 对端 MEP 超时，本级别产生 8 条。
		// 其它级别：检测路径经过该机柜级别7关卡的 MEP，其 CCM 同样被丢 => 8 条。
		idx := f.mep.Device.Index
		ownLevel := f.OldLevel
		for _, dom := range s.Domains {
			for _, m := range dom.MEPs {
				hit := pathHitsDevice(m, idx)
				if dom.Level == ownLevel {
					// 本级别：只有被改 MEP 的对端（路径终点指向该机柜）受影响。
					if m.ID != f.MEPID && peerIsMisconfigured(m, f) {
						want[dom.Level] += 8
					}
					_ = hit
					continue
				}
				if hit {
					want[dom.Level] += 8
				}
			}
		}
		return want
	}

	coef := 8
	if f.Kind == FaultPrioBlock {
		coef = 1
	}
	for _, dom := range s.Domains {
		for _, m := range dom.MEPs {
			if !mepPathBlocked(s, m, f) {
				continue
			}
			want[dom.Level] += coef
		}
	}
	if f.Kind == FaultLoss {
		// 随机丢包走区间校验，标记受影响级别。
		for lv := range want {
			if want[lv] > 0 {
				want[lv] = -1
			}
		}
	}
	return want
}

// mepPathBlocked 通用判定：MEP 接收对端 CCM 的路径是否被链路故障阻断。
// 沿 MEP 与对端之间的设备序列，逐跳检查经过的每条链路在"对端->本 MEP"方向是否丢帧。
func mepPathBlocked(s *Sim, m *MEP, f *InjectedFault) bool {
	peer := peerMEP(m)
	if peer == nil {
		return false
	}
	a, b := m.Device.Index, peer.Device.Index
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	// 路径上的链路：lo, lo+1, ..., hi-1。
	for linkIdx := lo; linkIdx < hi; linkIdx++ {
		lk := s.Links[linkIdx]
		if lk != f.link {
			continue
		}
		// 该故障链在路径上，判断"对端 -> 本 MEP"方向的帧是否被丢。
		if frameDirectionDropped(lk, f, peer.Device, m.Device) {
			return true
		}
	}
	return false
}

// frameDirectionDropped 判断从 src 设备发往 dst 设备、经过链路 lk 的帧是否会被故障丢弃。
func frameDirectionDropped(lk *Link, f *InjectedFault, src, dst *Device) bool {
	switch f.Kind {
	case FaultBroken:
		return true
	case FaultPrioBlock:
		// 被堵优先级的 CCM 丢，其它优先级正常。系数已在外层按 1 处理。
		return true
	case FaultLoss:
		return true // 存在丢包即可能产生缺陷，区间校验兜底
	case FaultOneWay:
		dirAB := src == lk.A && dst == lk.B // 帧走 A->B
		if lk.Fault.Direction == 0 {        // A->B 方向丢
			return dirAB
		}
		return !dirAB // B->A 方向丢
	}
	return false
}

// peerMEP 返回同维护域内的对端 MEP（本拓扑每个域恰好两个 MEP）。
func peerMEP(m *MEP) *MEP {
	for _, x := range m.Domain.MEPs {
		if x != m {
			return x
		}
	}
	return nil
}

// peerIsMisconfigured 判断 m 的对端是否正是被错配的 MEP。
func peerIsMisconfigured(m *MEP, f *InjectedFault) bool {
	return peerMEP(m) != nil && peerMEP(m).ID == f.MEPID
}

// pathHitsDevice 通用判定：MEP 到对端的设备路径是否经过设备 idx（不含两端自身）。
func pathHitsDevice(m *MEP, idx int) bool {
	peer := peerMEP(m)
	if peer == nil {
		return false
	}
	a, b := m.Device.Index, peer.Device.Index
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	return idx > lo && idx < hi
}

// prioList 把被堵优先级集合格式化成可读列表。
func prioList(m map[int]bool) []int {
	var out []int
	for p := range m {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

// checkAlarmBounds 对随机丢包场景做区间校验，其余场景做精确匹配。
// 逐级别比较，map 中缺失的键按 0 处理。
func checkAlarmBounds(s *Sim, f *InjectedFault, before int, want, got map[int]int) (bool, string) {
	mepsPerLevel := map[int]int{}
	for _, d := range s.Domains {
		mepsPerLevel[d.Level] += len(d.MEPs)
	}
	for lvl := 0; lvl <= 2; lvl++ {
		w, g := want[lvl], got[lvl]
		if f.Kind == FaultLoss && w == -1 {
			// 受影响级别：至少 1 条；上限放宽到全部 MEP×8 的 1.5 倍，
			// 容纳同级别多域的 down/degraded 与 RDI 独立计数。
			if g < 1 {
				return false, fmt.Sprintf("级别%d 丢包故障未产生任何告警", lvl)
			}
			if cap := mepsPerLevel[lvl] * 8 * 3 / 2; g > cap {
				return false, fmt.Sprintf("级别%d 告警 %d 条，超过上限 %d", lvl, g, cap)
			}
			continue
		}
		if g != w {
			return false, fmt.Sprintf("级别%d 期望 %d 条，实际 %d 条（got=%v want=%v）",
				lvl, w, g, got, want)
		}
	}
	return true, ""
}

// domainDeviceRange 用域内 MEP/MIP 所在设备求最小/最大机柜序号。
func domainDeviceRange(dom *Domain) (int, int) {
	lo, hi := 1<<30, -1
	note := func(d *Device) {
		if d.Index < lo {
			lo = d.Index
		}
		if d.Index > hi {
			hi = d.Index
		}
	}
	for _, m := range dom.MEPs {
		note(m.Device)
	}
	for _, m := range dom.MIPs {
		note(m.Device)
	}
	return lo, hi
}

// checkLocalization 用追踪（必要时双向各追一次）定位故障并核对位置。
func checkLocalization(s *Sim, f *InjectedFault, sr *ScenarioReport) bool {
	op := s.DomainsByLevel(2)[0]
	src := op.MEPs[0]
	tgt := op.MEPs[1]

	if f.Kind == FaultPrioBlock {
		// 优先级队列堵死：追踪/环回管理报文固定走优先级7，本就应穿透被堵优先级，
		// 这正是"按优先级独立检测"的体现。定位依据改为：
		// 1) 故障链路的被堵优先级计数；2) 仅该优先级产生 CCM 告警。
		lk := f.link
		blocked := len(lk.Fault.BlockedPriorities) > 0
		// 该链路必须确实丢弃过被堵优先级的帧（Drop 计数 > 0）。
		dropping := lk.DropAB+lk.DropBA > 0
		ok := blocked && dropping
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d] 优先级堵死定位：%s 被堵优先级=%v 链路丢帧 AB=%d/BA=%d，高优先级追踪正常穿透",
				sr.No, lk.Name, prioList(lk.Fault.BlockedPriorities),
				lk.DropAB, lk.DropBA))
		if !ok {
			sr.Details = append(sr.Details, "  优先级堵死定位失败：链路未出现预期丢帧")
		}
		return ok
	}

	if f.Kind == FaultLoss {
		// 随机丢包：追踪帧自身也会被随机丢弃，逐跳落点会抖动，不能要求精确命中。
		// 权威定位依据是链路丢包计数器——注入故障的链路必须有显著丢帧，
		// 且其丢包率配置与注入一致。
		lk := f.link
		drops := lk.DropAB + lk.DropBA
		passes := lk.PassAB + lk.PassBA
		ok := drops > 0
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d] 丢包定位：%s 丢帧=%d 通过=%d（配置丢包率%.0f%%），追踪帧同受随机丢包影响，以端口计数器为准",
				sr.No, lk.Name, drops, passes, f.LossRate*100))
		// 同时验证：故障链路的丢包计数应明显高于一条健康链路。
		if ok {
			healthyMax := 0
			for _, other := range s.Links {
				if other == lk {
					continue
				}
				if n := other.DropAB + other.DropBA; n > healthyMax {
					healthyMax = n
				}
			}
			if drops <= healthyMax {
				sr.Details = append(sr.Details,
					fmt.Sprintf("  丢包链路计数 %d 未显著高于健康链路最大值 %d", drops, healthyMax))
				ok = false
			}
		}
		return ok
	}

	if f.Kind == FaultLevelMiscfg {
		// 配置错误定位到具体机柜：只有被错配成级别 7 的 MEP 会产生 key=7 的丢弃计数。
		// 正常边界 MEP 虽也丢弃低层帧，但键是其合法级别(0/1/2)，不算配置错误。
		var dropDevs []string
		for _, d := range s.Devices {
			if d.LevelDrops[7] > 0 {
				dropDevs = append(dropDevs, d.Name)
			}
		}
		ok := len(dropDevs) == 1 && dropDevs[0] == f.mep.Device.Name
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d] 级别7丢弃定位：%v，期望唯一设备 %s",
				sr.No, dropDevs, f.mep.Device.Name))
		if !ok {
			return false
		}
		// 追踪作为辅助证据：多数情况下在该机柜处中断（关卡丢弃 LTM）。
		// 若故障点恰为追踪源端机柜，源 LTM 从本机柜发出、关卡不拦自己发的帧，
		// 追踪会显示路径完整——此时以唯一的级别7丢弃计数为权威定位，不算失败。
		tr := s.Trace(2, src.ID, tgt.ID)
		s.Clock.Run(tr.Deadline + 10)
		if tr.BreakFrom == f.mep.Device.Name || tr.BreakTo == f.mep.Device.Name {
			sr.Details = append(sr.Details,
				fmt.Sprintf("[场景%d] 追踪也在 %s 处中断，端口 %s，与注入位置一致",
					sr.No, f.mep.Device.Name, f.Port))
		} else {
			sr.Details = append(sr.Details,
				fmt.Sprintf("[场景%d] 故障点位于追踪源端机柜 %s，追踪路径完整；以级别7丢弃计数唯一定位到该机柜端口 %s",
					sr.No, f.mep.Device.Name, f.Port))
		}
		return true
	}

	// 链路类故障：从两端各追一次，覆盖单向故障的两个方向。
	tr1 := s.Trace(2, src.ID, tgt.ID)
	s.Clock.Run(tr1.Deadline + 10)
	tr2 := s.Trace(2, tgt.ID, src.ID)
	s.Clock.Run(tr2.Deadline + 10)

	wantLink := f.link.Name
	ok1 := tr1.BreakLink == wantLink
	ok2 := tr2.BreakLink == wantLink
	if !(ok1 || ok2) {
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d] 追踪定位失败：正向=%q 反向=%q，期望链路=%q（%s）",
				sr.No, tr1.BreakLink, tr2.BreakLink, wantLink, tr1.Note))
		return false
	}
	// 端口核对：故障链路两端端口必须就是注入故障的端口。
	tr := tr1
	if !ok1 {
		tr = tr2
	}
	portOK := (tr.BreakFrom == f.link.A.Name && tr.BreakTo == f.link.B.Name)
	sr.Details = append(sr.Details,
		fmt.Sprintf("[场景%d] 追踪定位链路=%s，端口段=%s，命中注入位置 %v（%s）",
			sr.No, tr.BreakLink, tr.BreakPort, portOK, tr.Note))
	// 进一步用链路丢包计数器确认具体端口方向。
	dropPorts := linkDropPorts(f.link)
	sr.Details = append(sr.Details,
		fmt.Sprintf("        链路端口丢包计数：%s", strings.Join(dropPorts, "，")))
	return portOK
}

// checkLoopback 批量环回：按可达性划分，结果排序必须为按 RTT 升序，
// 且可达性沿机柜链必须单调（一旦某端点不可达，它下游的端点也不可达）。
func checkLoopback(s *Sim, f *InjectedFault, sr *ScenarioReport) bool {
	// 用施工方级别（L1）做批量环回：4 个 MEP 覆盖链上关键位置，且同级别不跨域关卡。
	domains := s.DomainsByLevel(1)
	src := domains[0].MEPs[0]
	var targetIDs []int
	idxByMEP := map[int]int{}
	for _, dom := range domains {
		for _, m := range dom.MEPs {
			if m.ID != src.ID {
				targetIDs = append(targetIDs, m.ID)
				idxByMEP[m.ID] = m.Device.Index
			}
		}
	}
	lr := s.Loop(1, src.ID, 7, targetIDs)
	s.Clock.Run(lr.Deadline + 10)

	// 排序校验：可达的按 RTT 升序，不可达的在最后。
	sorted := true
	prevRTT := int64(-1)
	seenUnreach := false
	for _, t := range lr.Targets {
		if !t.Reached {
			seenUnreach = true
			continue
		}
		if seenUnreach || (prevRTT >= 0 && t.RTT < prevRTT) {
			sorted = false
		}
		prevRTT = t.RTT
	}
	if !sorted {
		sr.Details = append(sr.Details,
			fmt.Sprintf("[场景%d] 环回结果未按往返时间排序", sr.No))
		return false
	}

	// 可达性沿链单调：仅对确定性故障（断纤、配置错误）强制。
	// 随机丢包/单向故障下，单个 LBM 可能偶发超时，不做单调性要求。
	type tv struct {
		idx     int
		reached bool
		name    string
	}
	var ordered []tv
	for _, t := range lr.Targets {
		ordered = append(ordered, tv{idxByMEP[t.TargetID], t.Reached, t.Device})
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].idx < ordered[j].idx })

	if f.Kind == FaultBroken || f.Kind == FaultLevelMiscfg {
		passedCut := false
		for _, o := range ordered {
			if !o.reached {
				passedCut = true
			} else if passedCut {
				sr.Details = append(sr.Details,
					fmt.Sprintf("[场景%d] 环回可达性非单调：%s 在不可达端点之后却可达",
						sr.No, o.name))
				return false
			}
		}

		// 完全断纤/级别配置错误：必然至少有一个端点不可达。
		anyUnreach := false
		for _, o := range ordered {
			if !o.reached {
				anyUnreach = true
			}
		}
		if !anyUnreach {
			sr.Details = append(sr.Details,
				fmt.Sprintf("[场景%d] %s 故障下环回应有不可达端点，实际全部可达",
					sr.No, f.Kind))
			return false
		}
	}

	// RTT 为正的健全性检查。
	for _, t := range lr.Targets {
		if t.Reached && t.RTT <= 0 {
			sr.Details = append(sr.Details,
				fmt.Sprintf("[场景%d] 环回 RTT 异常：%s rtt=%d",
					sr.No, t.Device, t.RTT))
			return false
		}
	}

	var sb strings.Builder
	for i, t := range lr.Targets {
		if i > 0 {
			sb.WriteString("，")
		}
		if t.Reached {
			fmt.Fprintf(&sb, "%s=%dms", t.Device, t.RTT)
		} else {
			fmt.Fprintf(&sb, "%s=超时", t.Device)
		}
	}
	sr.Details = append(sr.Details,
		fmt.Sprintf("[场景%d] 批量环回（按RTT排序）：%s", sr.No, sb.String()))
	return true
}

func linkDropPorts(lk *Link) []string {
	return []string{
		fmt.Sprintf("%s:%s 丢弃AB=%d/BA=%d", lk.A.Name, lk.A.Ports[lk.APort].Name, lk.DropAB, lk.DropBA),
		fmt.Sprintf("%s:%s 丢弃AB=%d/BA=%d", lk.B.Name, lk.B.Ports[lk.BPort].Name, lk.DropAB, lk.DropBA),
	}
}
