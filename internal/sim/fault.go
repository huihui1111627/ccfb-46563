package sim

// 故障注入：固定种子随机在某个机柜的某个端口/某条链路上制造
// 光纤故障、单向收包、丢包、优先级队列堵死或级别配置错误。

// 故障类型常量。
const (
	FaultBroken      = "link-broken"     // 双向断纤
	FaultOneWay      = "link-oneway"     // 单向链路故障（一端收不到包）
	FaultLoss        = "link-loss"       // 丢包劣化
	FaultPrioBlock   = "prio-block"      // 某优先级队列堵死
	FaultLevelMiscfg = "level-misconfig" // MEP 级别配置错误
)

// InjectedFault 保存当前注入的故障信息（网页与自测都要用）。
type InjectedFault struct {
	Kind     string  `json:"kind"`
	LinkName string  `json:"linkName"`
	DeviceA  string  `json:"deviceA"`
	DeviceB  string  `json:"deviceB"`
	PortA    string  `json:"portA"`
	PortB    string  `json:"portB"`
	Device   string  `json:"device"` // level-misconfig 用
	Port     string  `json:"port"`
	MEPID    int     `json:"mepId"`
	OldLevel int     `json:"oldLevel"`
	NewLevel int     `json:"newLevel"`
	Priority int     `json:"priority"`
	LossRate float64 `json:"lossRate"`
	Detail   string  `json:"detail"`
	link     *Link
	mep      *MEP
}

// ActiveFault 返回当前活动故障（没有则 nil）。
func (s *Sim) ActiveFault() *InjectedFault { return s.activeFault }

// InjectFault 按 spec 注入故障；spec 留空的随机字段用 Sim 的固定种子随机源填充。
func (s *Sim) InjectFault(kind string) *InjectedFault {
	s.ClearFault()
	rng := s.Rng
	switch kind {
	case FaultBroken, FaultOneWay, FaultLoss, FaultPrioBlock:
		lk := s.Links[rng.Intn(len(s.Links))]
		f := &InjectedFault{Kind: kind, link: lk,
			LinkName: lk.Name,
			DeviceA:  lk.A.Name, DeviceB: lk.B.Name,
			PortA: lk.A.Ports[lk.APort].Name,
			PortB: lk.B.Ports[lk.BPort].Name,
		}
		switch kind {
		case FaultBroken:
			lk.Fault.Broken = true
			f.Detail = lk.Name + " 双向中断（光纤断开）"
		case FaultOneWay:
			dir := rng.Intn(2)
			lk.Fault.OneWay = true
			lk.Fault.Direction = dir
			if dir == 0 {
				f.Detail = lk.Name + " 单向故障：" + lk.A.Name + " 发往 " + lk.B.Name + " 的报文丢失"
			} else {
				f.Detail = lk.Name + " 单向故障：" + lk.B.Name + " 发往 " + lk.A.Name + " 的报文丢失"
			}
		case FaultLoss:
			rate := 0.3 + rng.Float64()*0.3 // 30%~60%，保证触发劣化但不断联
			lk.Fault.LossAB = rate
			lk.Fault.LossBA = rate
			f.LossRate = rate
			f.Detail = lk.Name + " 双向丢包，丢包率 " + pct(rate)
		case FaultPrioBlock:
			prio := rng.Intn(8)
			lk.Fault.BlockedPriorities = map[int]bool{prio: true}
			f.Priority = prio
			f.Detail = lk.Name + " 优先级 " + itoa(prio) + " 队列堵死，该优先级检测帧全部丢弃"
		}
		s.activeFault = f
		return f

	case FaultLevelMiscfg:
		// 随机挑一个非运营方级别的 MEP，把它的有效级别改成 7（高于所有域）。
		var candidates []*MEP
		for _, d := range s.Domains {
			if d.Level == 2 {
				continue
			}
			candidates = append(candidates, d.MEPs...)
		}
		m := candidates[rng.Intn(len(candidates))]
		f := &InjectedFault{
			Kind: FaultLevelMiscfg, mep: m,
			Device: m.Device.Name, Port: m.Device.Ports[m.Port].Name,
			MEPID: m.ID, OldLevel: m.Domain.Level, NewLevel: 7,
			Detail: m.Device.Name + " 的 MEP" + itoa(m.ID) +
				" 级别被错误配置为 7（应为 " + itoa(m.Domain.Level) + "），低级别检测帧将被丢弃",
		}
		m.EffectiveLevel = 7
		m.restart()
		s.activeFault = f
		return f
	}
	return nil
}

// RandomFault 用固定种子随机选一种故障类型并注入。
func (s *Sim) RandomFault() *InjectedFault {
	kinds := []string{FaultBroken, FaultOneWay, FaultLoss, FaultPrioBlock, FaultLevelMiscfg}
	return s.InjectFault(kinds[s.Rng.Intn(len(kinds))])
}

// ClearFault 清除当前故障，恢复链路/MEP 配置。
func (s *Sim) ClearFault() {
	f := s.activeFault
	if f == nil {
		return
	}
	if f.link != nil {
		f.link.Fault = LinkFault{}
	}
	if f.mep != nil {
		f.mep.EffectiveLevel = 0
		f.mep.restart()
	}
	s.activeFault = nil
}
