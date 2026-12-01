package sim

// MEP/MIP 的协议处理：CCM 连续性检测、丢包/劣化判定、
// RDI 远端缺陷、环回与追踪报文的终结/透传。

// ringWindow 丢包率统计窗口（周期数）。
const ringWindow = 10

// degradedThreshold 丢包率达到该比例但未失联时，报劣化告警。
const degradedThreshold = 0.2

func (m *MEP) start() {
	if m.remotes == nil {
		m.remotes = make(map[remoteKey]*remoteState)
	}
	if m.txSeq == nil {
		m.txSeq = make(map[int]uint32)
	}
	m.tickEvent = m.Device.Sim.Clock.Every(m.interval(), m.tick)
}

// restart 在级别被重新配置（故障注入）后，按新间隔重启周期任务。
func (m *MEP) restart() {
	if m.tickEvent != nil {
		m.Device.Sim.Clock.Cancel(m.tickEvent)
	}
	m.start()
}

// tick 每个检测间隔执行：发送 8 个优先级的 CCM，再评估远端状态。
func (m *MEP) tick() {
	s := m.Device.Sim
	for prio := 0; prio <= 7; prio++ {
		seq := m.txSeq[prio]
		m.txSeq[prio]++
		f := &Frame{
			Type:     FrameCCM,
			Level:    m.level(),
			Priority: prio,
			Seq:      seq,
			SrcMAC:   m.MAC,
			DstMAC:   ccmmac(m.level()),
			SenderID: m.ID,
			RDI:      m.anyDefect(prio),
			SentAt:   s.Clock.Now(),
		}
		m.Device.forward(m.Device.Ports[m.Port], f)
	}
	m.evaluate()
}

// anyDefect 本 MEP 在某优先级上是否存在任何缺陷（用于置 RDI）。
func (m *MEP) anyDefect(prio int) bool {
	for k, rs := range m.remotes {
		if k.prio != prio {
			continue
		}
		if rs.defect != "" || rs.rdi {
			return true
		}
	}
	return false
}

// handleCCM 处理到达本设备的 CCM。
// 规则3按"报文级别对应的同层实体"判定（一台设备可同时承载多个级别的 MEP）：
//   - 本设备存在该级别 MEP：同级别终结处理；
//   - 本设备存在比报文级别更高的 MEP：低级报文不得进入高层处理，丢弃并计数；
//   - 本设备只有更低级别的 MEP / 无 MEP：高级别报文原样透传（桥转发）。
func (d *Device) handleCCM(rxPort int, f *Frame) {
	if mep := d.mepAtLevel(f.Level); mep != nil {
		mep.recvCCM(f)
		return
	}
	hasHigher := false
	var topLevel int = -1
	for _, m := range d.MEPs {
		if m.level() > f.Level {
			hasHigher = true
			if m.level() > topLevel {
				topLevel = m.level()
			}
		}
	}
	if hasHigher {
		d.noteLevelDrop(topLevel)
		return
	}
	// 高级别或无对应实体：MIP 不终结 CCM，按桥透传。
	d.bridgeForward(rxPort, f)
}

func (d *Device) noteLevelDrop(mepLevel int) {
	if d.LevelDrops == nil {
		d.LevelDrops = make(map[int]int64)
	}
	d.LevelDrops[mepLevel]++
}

func (m *MEP) recvCCM(f *Frame) {
	k := remoteKey{mepID: f.SenderID, prio: f.Priority}
	rs, ok := m.remotes[k]
	if !ok {
		rs = newRemoteState(ringWindow)
		rs.ring.bucketID = make([]int64, ringWindow)
		for i := range rs.ring.bucketID {
			rs.ring.bucketID[i] = -1
		}
		m.remotes[k] = rs
	}
	rs.received++
	rs.lastCCM = m.Device.Sim.Clock.Now()
	rs.rdi = f.RDI

	// 序号差统计累计丢失（含回绕处理）。
	if rs.haveSeq {
		gap := int64(f.Seq - (rs.lastSeq + 1))
		if gap > 0 && gap < 1_000_000 {
			rs.missed += gap
		}
	} else {
		rs.haveSeq = true
	}
	rs.lastSeq = f.Seq

	// 按周期落桶，用于窗口丢包率。
	bucket := f.SentAt / m.interval()
	idx := bucket % ringWindow
	if rs.ring.bucketID[idx] != bucket {
		rs.ring.bucketID[idx] = bucket
		rs.ring.mark[idx] = false
		rs.ring.buckets++
		if rs.ring.buckets >= ringWindow {
			rs.ring.filled = true
		}
	}
	rs.ring.mark[idx] = true
}

// lossRate 计算窗口内丢包率；窗口未满时返回 0（数据不足不下结论）。
func (rs *remoteState) lossRate() float64 {
	if !rs.ring.filled {
		return 0
	}
	got := 0
	for _, b := range rs.ring.mark {
		if b {
			got++
		}
	}
	return 1 - float64(got)/float64(ringWindow)
}

// evaluate 周期性评估所有远端 MEP 的状态，维护告警边沿。
func (m *MEP) evaluate() {
	s := m.Device.Sim
	now := s.Clock.Now()
	for k, rs := range m.remotes {
		age := now - rs.lastCCM
		timeout := age > (m.interval()*7)/2 // 3.5 个间隔收不到即失联
		loss := rs.lossRate()

		var defect string
		switch {
		case timeout:
			defect = AlarmDown
		case loss >= degradedThreshold:
			defect = AlarmDegraded
		}

		// 本地缺陷告警的上升沿/恢复沿。
		if defect != rs.defect {
			if rs.defect != "" {
				s.clearAlarm(m, k.prio, rs.defect)
			}
			if defect != "" {
				detail := "对端 MEP" + itoa(k.mepID) + " 优先级" + itoa(k.prio)
				if defect == AlarmDown {
					detail += " 连续性丢失（超时 " + itoa64(age) + "ms）"
				} else {
					detail += " 丢包率 " + pct(loss) + " 超阈值"
				}
				s.raiseAlarm(m, k.prio, defect, detail)
			}
			rs.defect = defect
		}

		// RDI 远端缺陷指示（本地无缺陷时才单独成警）。
		rdiOn := rs.rdi && defect == ""
		if rdiOn && !rs.rdiAlarm {
			s.raiseAlarm(m, k.prio, AlarmRDI,
				"对端 MEP"+itoa(k.mepID)+" 优先级"+itoa(k.prio)+" 上报 RDI 远端缺陷")
			rs.rdiAlarm = true
		} else if !rdiOn && rs.rdiAlarm {
			s.clearAlarm(m, k.prio, AlarmRDI)
			rs.rdiAlarm = false
		}
	}
}
