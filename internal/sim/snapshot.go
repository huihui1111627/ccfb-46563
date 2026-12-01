package sim

// Snapshot 组装网页所需的完整只读视图。

type PortView struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Peer  string `json:"peer"` // 对端设备:端口
}

type LinkView struct {
	Name    string  `json:"name"`
	A       string  `json:"deviceA"`
	B       string  `json:"deviceB"`
	PortA   string  `json:"portA"`
	PortB   string  `json:"portB"`
	Latency int64   `json:"latency"`
	Broken  bool    `json:"broken"`
	OneWay  bool    `json:"oneWay"`
	LossAB  float64 `json:"lossAB"`
	LossBA  float64 `json:"lossBA"`
	DropAB  int     `json:"dropAB"`
	DropBA  int     `json:"dropBA"`
	PassAB  int     `json:"passAB"`
	PassBA  int     `json:"passBA"`
	Blocked []int   `json:"blockedPriorities"`
}

type RemoteView struct {
	PeerID   int     `json:"peerId"`
	Priority int     `json:"priority"`
	State    string  `json:"state"` // ok / degraded / down / rdi
	Received int64   `json:"received"`
	Missed   int64   `json:"missed"`
	LossRate float64 `json:"lossRate"`
	RDI      bool    `json:"rdi"`
	Age      int64   `json:"ageMs"`
}

type MEPView struct {
	ID             int          `json:"id"`
	Device         string       `json:"device"`
	Port           string       `json:"port"`
	Level          int          `json:"level"`
	EffectiveLevel int          `json:"effectiveLevel"`
	MAC            string       `json:"mac"`
	Remotes        []RemoteView `json:"remotes"`
}

type DomainView struct {
	Name     string    `json:"name"`
	Level    int       `json:"level"`
	Interval int64     `json:"intervalMs"`
	MEPs     []MEPView `json:"meps"`
	MIPs     []string  `json:"mips"`
}

type DeviceView struct {
	Name       string        `json:"name"`
	Index      int           `json:"index"`
	Ports      []PortView    `json:"ports"`
	LevelDrops map[int]int64 `json:"levelDrops"`
	MEPLevels  []int         `json:"mepLevels"`
	MIPLevels  []int         `json:"mipLevels"`
}

type Snapshot struct {
	Now        int64          `json:"nowMs"`
	Devices    []DeviceView   `json:"devices"`
	Links      []LinkView     `json:"links"`
	Domains    []DomainView   `json:"domains"`
	Alarms     []*Alarm       `json:"alarms"`
	AlarmCount map[int]int    `json:"alarmCountByLevel"`
	Bandwidth  []BwSnapshot   `json:"bandwidth"`
	Fault      *InjectedFault `json:"fault"`
	Traces     []*TraceResult `json:"traces"`
	Loops      []*LoopResult  `json:"loops"`
}

// Snapshot 生成当前状态快照。
func (s *Sim) Snapshot() Snapshot {
	snap := Snapshot{Now: s.Clock.Now(), Fault: s.activeFault}

	for _, d := range s.Devices {
		dv := DeviceView{
			Name: d.Name, Index: d.Index, LevelDrops: d.LevelDrops,
		}
		for _, p := range d.Ports {
			pv := PortView{Index: p.Index, Name: p.Name}
			if p.Link != nil {
				if p.Link.A == d {
					pv.Peer = p.Link.B.Name + ":" + p.Link.B.Ports[p.Link.BPort].Name
				} else {
					pv.Peer = p.Link.A.Name + ":" + p.Link.A.Ports[p.Link.APort].Name
				}
			} else if s.Station != nil && s.Station.Device == d && s.Station.AttachPort == p.Index {
				pv.Peer = s.Station.Name
			}
			dv.Ports = append(dv.Ports, pv)
		}
		for _, m := range d.MEPs {
			dv.MEPLevels = append(dv.MEPLevels, m.level())
		}
		for _, m := range d.MIPs {
			dv.MIPLevels = append(dv.MIPLevels, m.Domain.Level)
		}
		snap.Devices = append(snap.Devices, dv)
	}

	for _, lk := range s.Links {
		lv := LinkView{
			Name: lk.Name, A: lk.A.Name, B: lk.B.Name,
			PortA: lk.A.Ports[lk.APort].Name, PortB: lk.B.Ports[lk.BPort].Name,
			Latency: lk.Latency,
			Broken:  lk.Fault.Broken, OneWay: lk.Fault.OneWay,
			LossAB: lk.Fault.LossAB, LossBA: lk.Fault.LossBA,
			DropAB: lk.DropAB, DropBA: lk.DropBA, PassAB: lk.PassAB, PassBA: lk.PassBA,
		}
		for p := range lk.Fault.BlockedPriorities {
			lv.Blocked = append(lv.Blocked, p)
		}
		snap.Links = append(snap.Links, lv)
	}

	for _, dom := range s.Domains {
		dv := DomainView{Name: dom.Name, Level: dom.Level, Interval: dom.Interval}
		for _, m := range dom.MEPs {
			mv := MEPView{
				ID: m.ID, Device: m.Device.Name,
				Port:  m.Device.Ports[m.Port].Name,
				Level: dom.Level, EffectiveLevel: m.level(), MAC: m.MAC,
			}
			for k, rs := range m.remotes {
				st := "ok"
				if rs.defect != "" {
					st = rs.defect
				} else if rs.rdi {
					st = AlarmRDI
				}
				mv.Remotes = append(mv.Remotes, RemoteView{
					PeerID: k.mepID, Priority: k.prio, State: st,
					Received: rs.received, Missed: rs.missed,
					LossRate: rs.lossRate(), RDI: rs.rdi,
					Age: s.Clock.Now() - rs.lastCCM,
				})
			}
			sortRemotes(mv.Remotes)
			dv.MEPs = append(dv.MEPs, mv)
		}
		for _, mp := range dom.MIPs {
			dv.MIPs = append(dv.MIPs, mp.Device.Name)
		}
		snap.Domains = append(snap.Domains, dv)
	}

	snap.Alarms = append(snap.Alarms, s.Alarms...)
	snap.AlarmCount = map[int]int{}
	for _, a := range s.Alarms {
		if a.Kind == AlarmClear {
			continue
		}
		snap.AlarmCount[a.Level]++
	}
	snap.Bandwidth = append(snap.Bandwidth, s.BwHistory...)
	for _, r := range s.traces {
		snap.Traces = append(snap.Traces, r)
	}
	for _, r := range s.loops {
		snap.Loops = append(snap.Loops, r)
	}
	return snap
}

func sortRemotes(r []RemoteView) {
	for i := 1; i < len(r); i++ {
		for j := i; j > 0; j-- {
			if r[j].Priority < r[j-1].Priority ||
				(r[j].Priority == r[j-1].Priority && r[j].PeerID < r[j-1].PeerID) {
				r[j], r[j-1] = r[j-1], r[j]
			}
		}
	}
}
