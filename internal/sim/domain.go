package sim

// 维护域（Maintenance Domain）：层级化的管理范围。
// 级别 0..7，数值越大级别越高。低层检测报文不能进入高层处理实体；
// 每个级别有独立的检测间隔（高层间隔长、低层间隔短）。

// Domain 描述一个维护域。
type Domain struct {
	Name     string
	Level    int
	Interval int64 // CCM 发送间隔，逻辑毫秒
	MEPs     []*MEP
	MIPs     []*MIP
	meptByID map[int]*MEP
}

// MEP 维护域端点（Maintenance association End Point）。
type MEP struct {
	ID     int
	Domain *Domain
	Device *Device
	Port   int // 绑定的设备端口（域边界朝外的端口）
	MAC    string
	// 远端 MEP 状态：key = 对端 MEP ID + 优先级
	remotes map[remoteKey]*remoteState
	txSeq   map[int]uint32 // 每个优先级独立序号
	// 级别被错误配置时使用（注入 level-misconfig 故障）：
	// EffectiveLevel>0 时，MEP 按该级别收发，与所属域级别不一致。
	EffectiveLevel int
	tickEvent      *Event
}

// MIP 维护域中间点（Maintenance domain Intermediate Point），
// 只响应 LTM 追踪，不产生/终结 CCM。
type MIP struct {
	Domain *Domain
	Device *Device
}

type remoteKey struct {
	mepID int
	prio  int
}

// seqRing 保存最近 window 个周期的收包标记，用于丢包率计算。
type seqRing struct {
	mark     []bool
	bucketID []int64 // 每个槽位对应的周期号，用于识别新桶
	buckets  int64   // 已出现过的桶数量
	filled   bool
}

type remoteState struct {
	lastCCM  int64
	lastSeq  uint32
	haveSeq  bool
	ring     *seqRing
	defect   string // "" / down / degraded
	rdi      bool
	rdiAlarm bool
	received int64
	missed   int64
}

func newRemoteState(window int) *remoteState {
	return &remoteState{ring: &seqRing{mark: make([]bool, window)}}
}

// level MEP 实际工作级别（正常等于域级别，配置错误时可能不同）。
func (m *MEP) level() int {
	if m.EffectiveLevel > 0 {
		return m.EffectiveLevel
	}
	return m.Domain.Level
}

// Level 返回 MEP 实际工作级别（导出方法，供自测/API 使用）。
func (m *MEP) Level() int { return m.level() }

// DomainLevel 返回 MEP 所属维护域的配置级别。
func (m *MEP) DomainLevel() int { return m.Domain.Level }

// interval 实际工作级别的检测间隔。
func (m *MEP) interval() int64 {
	return intervalForLevel(m.level())
}

// 各级别默认 CCM 间隔：级别越高间隔越长。
func intervalForLevel(level int) int64 {
	base := int64(200)
	return base << level // level0=200ms, 1=400, 2=800 ...
}
