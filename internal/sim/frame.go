package sim

// 检测报文（参照 IEEE 802.1ag CFM 概念）。
// 本模拟只实现协议运作所需字段，所有检测帧固定 128 字节，用于带宽统计。

// FrameType 检测报文类型。
type FrameType int

const (
	FrameCCM FrameType = iota + 1 // 连续性检测报文 Continuity Check
	FrameLBM                      // 环回请求 Loopback Message
	FrameLBR                      // 环回应答 Loopback Reply
	FrameLTM                      // 链路追踪 Link-Trace Message
	FrameLTR                      // 追踪应答 Link-Trace Reply
)

func (t FrameType) String() string {
	switch t {
	case FrameCCM:
		return "CCM"
	case FrameLBM:
		return "LBM"
	case FrameLBR:
		return "LBR"
	case FrameLTM:
		return "LTM"
	case FrameLTR:
		return "LTR"
	default:
		return "UNKNOWN"
	}
}

// FrameSize 检测帧固定长度（字节），含二层封装的名义大小。
const FrameSize = 128

// Frame 是在链路和设备之间传递的检测报文。
type Frame struct {
	Type     FrameType
	Level    int    // 维护域级别 0..7
	Priority int    // 业务优先级 0..7
	Seq      uint32 // 序号，对端据此算丢包
	SrcMAC   string // 发送端 MAC
	DstMAC   string // 目的 MAC（CCM 为组播，其余为单播）
	SenderID int    // 发送 MEP 的维护端点编号
	RDI      bool   // 远端缺陷指示 Remote Defect Indication
	TTL      int    // LTM 逐跳减 1
	TraceID  uint32 // 一次追踪请求的标识
	TargetID int    // LBM/LTM 的目标 MEP 编号
	SentAt   int64  // 发送时刻（逻辑毫秒），用于计算往返
	HopName  string // LTR 回填：回报设备名
	HopPort  string // LTR 回填：入端口名
	HopOK    bool   // LTR 回填：该跳是否正常
}

// 各级别 CCM 使用的组播目的 MAC（802.1ag 规定的 CCM 组播地址族）。
func ccmmac(level int) string {
	return macf(0x01, 0x80, 0xC2, 0x00, 0x00, byte(0x30+level))
}

// CCMDstMAC 返回某维护域级别的 CCM 组播地址。
func CCMDstMAC(level int) string { return ccmmac(level) }
