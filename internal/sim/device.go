package sim

import "fmt"

// 交换设备：一台二层网桥，带若干端口；同时承载各层维护域的 MEP/MIP。

// Port 设备端口。
type Port struct {
	Index int
	Name  string
	Link  *Link // 对端链路，nil 表示未接线（如接管理站的端口）
}

// Device 交换设备（机柜里的一台交换机）。
type Device struct {
	Index int
	Name  string
	MAC   string
	Sim   *Sim
	Ports []*Port
	MEPs  []*MEP // 本设备上的全部维护端点（可跨多个维护域）
	MIPs  []*MIP
	fdb   map[string]int // MAC 学习表：目的 MAC -> 端口

	// LevelDrops: key=MEP 工作级别，value=被该 MEP 丢弃的低级别报文数。
	LevelDrops map[int]int64
}

// macf 格式化 MAC 地址。
func macf(b ...byte) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

// mepAtLevel 返回本设备上指定工作级别的 MEP（没有则 nil）。
func (d *Device) mepAtLevel(level int) *MEP {
	for _, m := range d.MEPs {
		if m.level() == level {
			return m
		}
	}
	return nil
}

// mipAtLevel 返回本设备上指定级别的 MIP。
func (d *Device) mipAtLevel(level int) *MIP {
	for _, m := range d.MIPs {
		if m.Domain.Level == level {
			return m
		}
	}
	return nil
}

// receive 是帧进入设备的统一入口（含延迟投递后的本地处理）。
func (d *Device) receive(rxPort int, f *Frame) {
	// 先做 MAC 学习（组播不学）。
	if f.DstMAC != CCMDstMAC(f.Level) {
		d.fdb[f.SrcMAC] = rxPort
	}

	switch f.Type {
	case FrameCCM:
		d.handleCCM(rxPort, f)
	case FrameLBM:
		d.handleLBM(rxPort, f)
	case FrameLBR:
		d.handleLBR(rxPort, f)
	case FrameLTM:
		d.handleLTM(rxPort, f)
	case FrameLTR:
		d.handleLTR(rxPort, f)
	}
}

// LevelDrops 记录每个 MEP 丢弃低级报文的计数（字段见 Device）。

// flood 向除入端口外的所有接线端口洪泛。
func (d *Device) flood(rxPort int, f *Frame) {
	for _, p := range d.Ports {
		if p.Index == rxPort || p.Link == nil {
			continue
		}
		d.forward(p, f)
	}
}

// forward 从指定端口发出一帧。
func (d *Device) forward(p *Port, f *Frame) {
	if p.Link == nil {
		// 接管理站的端口：直接交给管理站。
		if d.Sim.Station != nil && d.Sim.Station.AttachPort == p.Index && d.Sim.Station.Device == d {
			d.Sim.Station.receive(f)
		}
		return
	}
	d.Sim.countBytes(f.Level)
	p.Link.send(d, p.Index, f)
}

// bridgeForward 普通二层转发：已知单播按 FDB，未知单播/组播洪泛。
func (d *Device) bridgeForward(rxPort int, f *Frame) {
	// 管理站所在设备：目的为管理站 MAC 的帧直接上交。
	st := d.Sim.Station
	if st != nil && d == st.Device && f.DstMAC == st.MAC {
		st.receive(f)
		return
	}
	// CCM 组播
	if f.DstMAC == CCMDstMAC(f.Level) {
		d.flood(rxPort, f)
		return
	}
	if out, ok := d.fdb[f.DstMAC]; ok && out != rxPort {
		if p := d.Ports[out]; p.Link != nil || d.stationOnPort(out) {
			d.forward(d.Ports[out], f)
			return
		}
	}
	d.flood(rxPort, f)
}

func (d *Device) stationOnPort(port int) bool {
	st := d.Sim.Station
	return st != nil && st.Device == d && st.AttachPort == port
}
