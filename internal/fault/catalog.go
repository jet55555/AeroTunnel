package fault

// Thresholds are deliberately conservative. They are versioned with
// CatalogVersion and must be calibrated against confirmed field outcomes before
// being tightened or used for automatic actions.
const (
	WaterDeltaWarnC     = 10.0
	LowHashRatioLimit   = 0.75
	LowHashMinUptimeSec = 600
	StartupGraceSec     = 120
)

const (
	sourceTelemetry = "设备遥测与通用只读规则"
	sourceField     = "现场故障复盘（规则待更多实测校准）"
	sourceUnknown   = "设备回报原始值；当前知识库未收录，不作释义"
)

var coolingCauses = []string{
	"水冷板/散热通道堵塞、结垢或风道积灰，散热能力下降（现场同类故障中较常见）",
	"水阀未全开、滤网/快插/软管受阻折瘪，或水泵/冷却液流量不足",
	"风扇损坏、风道受阻或环境温度过高",
	"单板芯片、温感或接触异常导致局部热点（需与整体散热不足区分）",
}

var coolingChecks = []string{
	"先对比同排/同型号设备的进出水温差、板温与热点分布，勿盲目反复重启",
	"检查水阀、滤网、快插接头、软管是否折瘪、分水器及水冷板/散热通道是否堵塞，确认冷却液循环",
	"风冷机型检查风扇转速、进排风道与滤网积灰；水冷同时确认冷却液温度与流量",
	"若仅单板局部高温，断电后检查该板供电/排线与温感；必要时与正常槽位交叉对调定位",
}

var hashboardCauses = []string{
	"芯片或算力板本身异常（通信/初始化失败、掉板或性能下降）",
	"板间排线、插针、槽位接触不良或氧化",
	"供电铜排/电源到板卡电压不稳定，或散热/水路异常后触发保护",
	"固件升级、强制重启后初始化未完成或固件/硬件不匹配",
}

var hashboardChecks = []string{
	"先记录型号、固件和原始错误码，避免在硬件未恢复时反复升级固件或强制重启",
	"断电后检查异常槽位排线、插针、铜排与渗水/受潮痕迹；按厂商允许方式交叉对调排线或槽位定位",
	"优先核对整机温度、水路/风道与供电状态，再判断是否单板/芯片故障",
	"若交叉对调后故障随板移动，联系售后处理板卡；随槽位移动则查排线/控制板通道",
}

var powerCauses = []string{
	"电源模块、供电线/铜排或输入电压异常",
	"电源管理/保护策略触发（例如断网保护、功耗模式限制或过载保护）",
	"功耗采样或电源通信异常",
	"散热/负载异常导致保护断电后未能正常恢复",
}

var powerChecks = []string{
	"核对固件功耗/电源模式和保护策略，确认是否有断网保护、User/自定义档位等上下文",
	"由现场人员检查输入电压、电源线、空开和电源模块指示灯；带电测量/拆机由专业人员操作",
	"先排除水冷板堵塞、风扇停转、过温和其他板卡短路；存在短路/烧灼/渗水迹象时不要反复上电重启",
	"保留当时功耗、PSU 原始错误码、固件与前后日志，联系售后或电源供应商处理",
}

var configCauses = []string{
	"刚上架尚未配置矿池，或矿池地址/矿工名未填写完整",
	"矿池地址、算法/币种不匹配，或矿工名账号错误",
	"矿池处于禁用/故障状态，或网络/DNS 无法访问目标矿池",
}

var configChecks = []string{
	"这是待配置项，不是硬件故障；在批量改池中填写有效矿池地址、矿工名和密码并确认匹配算法/币种",
	"下发后等待矿机连接矿池并提交份额；若仍为零算力，再查看网络/矿池活性和厂商错误码",
}

var offlineCauses = []string{
	"网线、交换机端口或局域网链路中断",
	"矿机未上电、电源异常或控制板未启动",
	"设备 IP 变更或尚未完成启动",
}

var offlineChecks = []string{
	"先看同交换机/同网段其他矿机是否同时离线，再检查网线、端口和矿机电源/指示灯",
	"确认近期是否修改过网络配置或 DHCP 分配；新设备等待启动后重新扫描",
	"在原因不明时不要连续强制断电重启；若同排多台同时掉线，优先排查供电与交换网络",
}

var zeroHashCauses = []string{
	"尚未开始挖矿或解析配置/矿池未就绪",
	"芯片/算力板初始化失败、掉板或连接异常",
	"散热/水路异常触发保护，或电源供电未正常拉起",
	"固件模式（休眠/低功耗/User/自定义档位）或升级/调频未完成",
}

var zeroHashChecks = []string{
	"先确认已配置有效矿池且模式不是休眠/停挖，再查看厂商错误码与矿机最近日志",
	"对比功耗、温度与板卡在线状态：有温度/水路异常先查散热板、滤网和循环；多板掉线查供电",
	"单板或芯片 ID 异常按安全流程检查排线/槽位并交叉对调；不要在原因不明时盲目升级固件",
	"记录型号/固件/原始码；需要时导出诊断包交由售后或用脱敏样本继续核验",
}

var lowHashCauses = []string{
	"散热受阻、局部热点或冷却液/风量不足导致降频",
	"芯片/算力板体质或通信异常、升频未完成",
	"电源/功耗模式限制（低功耗、User 自定义模式或保护降频）",
	"算力统计处于启机爬坡阶段或当前为临时低档位",
}

var lowHashChecks = []string{
	"确认矿机非休眠/正常爬坡，比较同型号同档位的功耗、温度、水温和频率",
	"先排查水冷板/水路堵塞、滤网和风道，并核对功耗与实际算力是否同步偏低",
	"检查芯片/槽位错误码、Upfreq/有效芯片数和排线供电；必要时按安全流程交叉对调",
	"连续观察趋势并保留原始厂商码，不要仅凭单次采样判定硬件损坏",
}

type vendorCodeInfo struct {
	Code       string
	Category   string
	Severity   string
	Confidence string
	Title      string
	Summary    string
	Causes     []string
	Checks     []string
	Source     string
}

var whatsMinerCodeRules = map[string]vendorCodeInfo{
	"540": {
		Code: "whatsminer_board_chip_id_540", Category: CategoryHashboard, Severity: SeverityError, Confidence: ConfidenceReported,
		Title: "设备报告错误码 540（Slot0 读取芯片 ID 异常）", Summary: "设备返回 540；按现场记录多与算力板读取芯片 ID 失败相关，具体部件需结合温度、供电和槽位交叉验证。",
		Causes: []string{"Slot0 算力板/芯片通信或初始化异常", "排线、插针、槽位接触不良，或供电/散热异常", "固件启动/升频流程异常"},
		Checks: hashboardChecks, Source: sourceField,
	},
	"541": {
		Code: "whatsminer_board_chip_id_541", Category: CategoryHashboard, Severity: SeverityError, Confidence: ConfidenceReported,
		Title: "设备报告错误码 541（Slot1 读取芯片 ID 异常）", Summary: "设备返回 541；按现场记录多与算力板读取芯片 ID 失败相关，具体部件需结合温度、供电和槽位交叉验证。",
		Causes: []string{"Slot1 算力板/芯片通信或初始化异常", "排线、插针、槽位接触不良，或供电/散热异常", "固件启动/升频流程异常"},
		Checks: hashboardChecks, Source: sourceField,
	},
	"543": {
		Code: "whatsminer_board_chip_id_543", Category: CategoryHashboard, Severity: SeverityError, Confidence: ConfidenceReported,
		Title: "设备报告错误码 543（54x 算力板通信/初始化异常）", Summary: "设备返回 54x 号段错误；按现场记录同类报错集中在算力板寻卡/通信链路。",
		Causes: []string{"算力板/芯片读取或初始化失败", "排线、槽位连接或供电/散热异常"},
		Checks: hashboardChecks, Source: sourceField,
	},
	"2050": {
		Code: "whatsminer_pool_switch_failed", Category: CategoryConfig, Severity: SeverityWarn, Confidence: ConfidenceLikely,
		Title: "设备报告错误码 2050（矿池切换失败）", Summary: "设备未能切换到配置的矿池，先排查地址/算法/账号与网络，而不是直接判硬件故障。",
		Causes: []string{"矿池地址、端口或 DNS 不可达", "矿池/算法或矿工账号配置错误", "网络放行、代理或矿池临时故障"},
		Checks: []string{"确认矿池 URL、端口、账号与算法匹配；用其他矿机/网络对比同矿池状态", "检查网络/DNS/代理和矿池公告，修正后再观察连接与接受份额"},
		Source: sourceField,
	},
}

var bitdeerCodeRules = map[string]vendorCodeInfo{
	"E_TEMP": {
		Code: "bitdeer_temp_error", Category: CategoryCooling, Severity: SeverityWarn, Confidence: ConfidencePossible,
		Title: "设备报告错误码 E_TEMP（疑似温度/散热相关）", Summary: "字段原文为 E_TEMP；在厂商文档/型号样本进一步确认前，仅作为温度或温感相关线索。",
		Causes: coolingCauses, Checks: coolingChecks, Source: sourceField,
	},
}
