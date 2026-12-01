package sim

import (
	"sort"
)

// 拓扑构建：几十台设备按桥上真实机柜顺序排成长链，
// 划分三层维护域（运营方整段 / 施工方两段 / 班组四个小段）。

// BuildBridge 构建 nDev 台设备的长链桥接网络与三层维护域。
func BuildBridge(s *Sim, nDev int) {
	// 1) 设备
	for i := 0; i < nDev; i++ {
		d := &Device{
			Index: i,
			Name:  "机柜" + itoa(i+1),
			MAC:   macf(0x02, 0x00, 0x00, 0x00, 0x00, byte(i+1)),
			Sim:   s,
			fdb:   make(map[string]int),
		}
		// 端口 0、1 用于链式互联，端口 2 预留给管理站/扩展。
		d.Ports = []*Port{
			{Index: 0, Name: "GE0/0/" + itoa(1)},
			{Index: 1, Name: "GE0/0/" + itoa(2)},
			{Index: 2, Name: "GE0/0/" + itoa(3)},
		}
		s.Devices = append(s.Devices, d)
	}

	// 2) 链路（按机柜顺序串联）
	for i := 0; i < nDev-1; i++ {
		a, b := s.Devices[i], s.Devices[i+1]
		lk := &Link{
			Name: "链路-" + itoa(i+1),
			A:    a, APort: 1,
			B: b, BPort: 0,
			Latency: 2 + int64(i%3), // 2~4ms 单向延迟，确定性
			rng:     s.Rng,
		}
		a.Ports[1].Link = lk
		b.Ports[0].Link = lk
		s.Links = append(s.Links, lk)
	}

	// 3) 三层维护域划分
	//    运营方 level2：整段 0..nDev-1
	//    施工方 level1：两段，前半 / 后半
	//    班组   level0：四个小段
	opDomain := &Domain{Name: "运营方维护域", Level: 2, Interval: intervalForLevel(2), meptByID: map[int]*MEP{}}
	s.Domains = append(s.Domains, opDomain)
	mid := nDev / 2
	c1 := &Domain{Name: "施工方A维护域", Level: 1, Interval: intervalForLevel(1), meptByID: map[int]*MEP{}}
	c2 := &Domain{Name: "施工方B维护域", Level: 1, Interval: intervalForLevel(1), meptByID: map[int]*MEP{}}
	s.Domains = append(s.Domains, c1, c2)
	q := nDev / 4
	crewSpans := [][2]int{{0, q - 1}, {q, mid - 1}, {mid, mid + q - 1}, {mid + q, nDev - 1}}
	var crewDomains []*Domain
	for i := range crewSpans {
		cd := &Domain{Name: "班组" + string(rune('A'+i)) + "维护域", Level: 0, Interval: intervalForLevel(0), meptByID: map[int]*MEP{}}
		crewDomains = append(crewDomains, cd)
		s.Domains = append(s.Domains, cd)
	}

	// 4) 各域边界放 MEP，内部设备放 MIP
	mepID := 0
	putMEP := func(dom *Domain, dev *Device, port int) *MEP {
		mepID++
		m := &MEP{
			ID: mepID, Domain: dom, Device: dev, Port: port,
			MAC: macf(0x02, 0x10+byte(dom.Level), byte(dom.Level), 0, 0, byte(mepID)),
		}
		dev.MEPs = append(dev.MEPs, m)
		dom.MEPs = append(dom.MEPs, m)
		dom.meptByID[m.ID] = m
		return m
	}
	putMIP := func(dom *Domain, dev *Device) {
		mp := &MIP{Domain: dom, Device: dev}
		dev.MIPs = append(dev.MIPs, mp)
		dom.MIPs = append(dom.MIPs, mp)
	}

	// 链式接线约定：设备 i 的端口1 接设备 i+1 的端口0。
	// MEP 朝域内方向发检测帧：左边界 MEP 用端口1（向右），
	// 右边界 MEP 用端口0（向左）。
	// 运营方：首末设备，朝链内的端口。
	putMEP(opDomain, s.Devices[0], 1)
	putMEP(opDomain, s.Devices[nDev-1], 0)
	for i := 1; i < nDev-1; i++ {
		putMIP(opDomain, s.Devices[i])
	}
	// 施工方两段
	for idx, dom := range []*Domain{c1, c2} {
		span := [2]int{0, mid - 1}
		if idx == 1 {
			span = [2]int{mid, nDev - 1}
		}
		putMEP(dom, s.Devices[span[0]], 1)
		putMEP(dom, s.Devices[span[1]], 0)
		for i := span[0] + 1; i < span[1]; i++ {
			putMIP(dom, s.Devices[i])
		}
	}
	// 班组四个小段
	for idx, dom := range crewDomains {
		sp := crewSpans[idx]
		putMEP(dom, s.Devices[sp[0]], 1)
		putMEP(dom, s.Devices[sp[1]], 0)
		for i := sp[0] + 1; i < sp[1]; i++ {
			putMIP(dom, s.Devices[i])
		}
	}

	// 5) 管理站挂在首台设备的端口 2
	s.Station = &Station{
		Name: "运维管理站", MAC: macf(0x02, 0xFF, 0xFF, 0, 0, 1),
		Device: s.Devices[0], AttachPort: 2, sim: s,
	}
	s.Devices[0].Ports[2].Link = nil
}

// ---- 查找辅助 ----

func (s *Sim) findMEP(level, id int) *MEP {
	for _, d := range s.Domains {
		if d.Level != level {
			continue
		}
		if m := d.meptByID[id]; m != nil {
			return m
		}
	}
	return nil
}

func (s *Sim) deviceByName(name string) *Device {
	for _, d := range s.Devices {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// linkBetween 返回按设备索引相邻的链路。
func (s *Sim) linkBetween(aIdx, bIdx int) *Link {
	if aIdx > bIdx {
		aIdx, bIdx = bIdx, aIdx
	}
	if bIdx != aIdx+1 {
		return nil
	}
	return s.Links[aIdx]
}

// inPortOf 追踪应答里跳点的入端口名（取该设备朝向源方向的端口）。
func (s *Sim) inPortOf(name string) string {
	d := s.deviceByName(name)
	if d == nil {
		return ""
	}
	if d.Index == 0 {
		return d.Ports[0].Name
	}
	return d.Ports[0].Name
}

func sortLoopTargets(t []LoopTarget) {
	sort.SliceStable(t, func(i, j int) bool {
		if t[i].Reached != t[j].Reached {
			return t[i].Reached
		}
		return t[i].RTT < t[j].RTT
	})
}
