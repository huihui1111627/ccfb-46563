package sim

// 链路：连接两个设备端口，可注入单向故障、丢包、延迟、按优先级堵队列。

import "math/rand"

// LinkFault 描述一条链路上的故障/劣化配置。
type LinkFault struct {
	// 方向：true=仅 A->B 方向故障（单向收不到包），false=双向。
	OneWay    bool
	Direction int // 单向时生效：0 表示 A->B，1 表示 B->A

	// 双向链路中断（物理断纤），两个方向都不通。
	Broken bool

	// 丢包率 0..1，按方向独立作用于每条检测帧。
	LossAB float64
	LossBA float64

	// BlockedPriorities：被堵死的优先级集合，命中的帧直接丢弃。
	// 用来模拟某个优先级的队列拥塞，其它优先级照常通过。
	BlockedPriorities map[int]bool

	// 备注，例如故障注入时的可读描述。
	Note string
}

// Link 连接设备 A 的端口 pa 与设备 B 的端口 pb。
type Link struct {
	Name    string
	A       *Device
	APort   int
	B       *Device
	BPort   int
	Latency int64 // 单向传播延迟，逻辑毫秒
	Fault   LinkFault
	rng     *rand.Rand
	// 统计：每个方向实际通过/丢弃的帧数。
	PassAB, DropAB int
	PassBA, DropBA int
}

// 判定某方向上一帧是否应被丢弃。
// dirAB=true 表示 A->B。
func (l *Link) shouldDrop(f *Frame, dirAB bool) bool {
	ft := l.Fault
	// 物理断纤
	if ft.Broken {
		return true
	}
	// 单向故障
	if ft.OneWay && ((ft.Direction == 0 && dirAB) || (ft.Direction == 1 && !dirAB)) {
		return true
	}
	// 优先级队列堵死
	if ft.BlockedPriorities != nil && ft.BlockedPriorities[f.Priority] {
		return true
	}
	// 随机丢包
	loss := ft.LossAB
	if !dirAB {
		loss = ft.LossBA
	}
	if loss > 0 && l.rng.Float64() < loss {
		return true
	}
	return false
}

// send 从 srcDev 一侧把帧送入链路，按故障规则决定是否送达对端。
func (l *Link) send(srcDev *Device, inPort int, f *Frame) {
	dirAB := srcDev == l.A
	drop := l.shouldDrop(f, dirAB)
	if drop {
		if dirAB {
			l.DropAB++
		} else {
			l.DropBA++
		}
		return
	}
	if dirAB {
		l.PassAB++
	} else {
		l.PassBA++
	}
	lat := l.Latency
	dst := l.B
	rxPort := l.BPort
	if !dirAB {
		dst = l.A
		rxPort = l.APort
	}
	// 延迟投递：由调度器在 lat 毫秒后把帧交给对端设备。
	frame := f
	port := rxPort
	dev := dst
	l.A.Sim.Clock.After(lat, func() {
		dev.receive(port, frame)
	})
}
