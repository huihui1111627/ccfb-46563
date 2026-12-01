package sim

import "fmt"

// 环回（LBM/LBR）与链路追踪（LTM/LTR）的设备侧处理。

// handleLBM 处理环回请求：目标 MEP 回应 LBR，其余设备按桥转发。
func (d *Device) handleLBM(rxPort int, f *Frame) {
	// 级别关卡：本设备存在比报文级别更高的 MEP 时丢弃并计数；同级别正常处理。
	hasHigher := false
	topLevel := -1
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
	if mep := d.mepAtLevel(f.Level); mep != nil && mep.ID == f.TargetID {
		reply := &Frame{
			Type:     FrameLBR,
			Level:    f.Level,
			Priority: f.Priority,
			Seq:      f.Seq,
			SrcMAC:   mep.MAC,
			DstMAC:   f.SrcMAC,
			SenderID: mep.ID,
			TargetID: f.SenderID,
			TraceID:  f.TraceID,
			SentAt:   f.SentAt,
		}
		d.forward(d.Ports[rxPort], reply)
		return
	}
	d.bridgeForward(rxPort, f)
}

// handleLBR 环回应答：单播回管理站，按 FDB 逐跳转发。
func (d *Device) handleLBR(rxPort int, f *Frame) {
	st := d.Sim.Station
	if d == st.Device {
		st.receive(f)
		return
	}
	d.bridgeForward(rxPort, f)
}

// handleLTM 处理追踪请求：每台同级别设备（MIP/MEP）都回报 LTR，
// 然后继续向前转发，逐跳减 TTL。
func (d *Device) handleLTM(rxPort int, f *Frame) {
	// 级别关卡：本设备存在比报文级别更高的 MEP 时，低级 LTM 丢弃计数；
	// 同级别 MEP/MIP 正常响应，更高级别报文透传。
	hasHigher := false
	topLevel := -1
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

	responded := false
	if mip := d.mipAtLevel(f.Level); mip != nil {
		d.sendLTR(rxPort, f)
		responded = true
	} else if mep := d.mepAtLevel(f.Level); mep != nil {
		d.sendLTR(rxPort, f)
		responded = true
		// 追踪到达目标 MEP：回报后不再继续向前。
		if mep.ID == f.TargetID {
			return
		}
	}

	if f.TTL <= 1 {
		return
	}
	f.TTL--
	if !responded {
		// 没有任何同级别维护实体的纯网桥：照常转发。
	}
	// 追踪沿途向下游继续传播（向除入端口外的所有端口）。
	d.flood(rxPort, f)
}

// sendLTR 由当前设备向管理站回报一跳。
func (d *Device) sendLTR(rxPort int, f *Frame) {
	st := d.Sim.Station
	ltr := &Frame{
		Type:     FrameLTR,
		Level:    f.Level,
		Priority: f.Priority,
		Seq:      f.Seq,
		SrcMAC:   d.MAC,
		DstMAC:   st.MAC,
		SenderID: f.SenderID,
		TraceID:  f.TraceID,
		TargetID: f.TargetID,
		SentAt:   f.SentAt,
		TTL:      f.TTL,
		HopName:  d.Name,
		HopPort:  d.Ports[rxPort].Name,
		HopOK:    true,
	}
	// LTR 沿入端口反向发回。
	d.forward(d.Ports[rxPort], ltr)
}

// handleLTR 追踪应答：逐跳转发回管理站。
func (d *Device) handleLTR(rxPort int, f *Frame) {
	if d == d.Sim.Station.Device {
		d.Sim.Station.receive(f)
		return
	}
	d.bridgeForward(rxPort, f)
}

// itoa / itoa64 / pct 小工具，避免到处引 strconv。
func itoa(v int) string     { return fmt.Sprintf("%d", v) }
func itoa64(v int64) string { return fmt.Sprintf("%d", v) }
func pct(v float64) string  { return fmt.Sprintf("%.0f%%", v*100) }
