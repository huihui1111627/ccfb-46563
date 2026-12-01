package main

import (
	"flag"
	"fmt"
	"os"

	"bridgenet/internal/sim"
)

// 用法：
//
//	bridgenet selftest            运行确定性自测并输出报告
//	bridgenet serve --addr :8080  启动网页 + API 服务
//	bridgenet --seed 42 --devices 30
func main() {
	if len(os.Args) > 1 && os.Args[1] == "selftest" {
		runSelfTest()
		return
	}
	runServe()
}

func runSelfTest() {
	fs := flag.NewFlagSet("selftest", flag.ExitOnError)
	seeds := fs.String("seeds", "1,2,3,4,5,6,7,8", "固定随机种子列表，逗号分隔")
	_ = fs.Parse(os.Args[2:])

	var seedList []int64
	for _, s := range splitCSV(*seeds) {
		var v int64
		fmt.Sscanf(s, "%d", &v)
		seedList = append(seedList, v)
	}
	if len(seedList) == 0 {
		seedList = []int64{1, 2, 3}
	}

	rep := sim.RunSelfTest(seedList)
	fmt.Println("================ 跨海大桥二层运维协议 自测报告 ================")
	for _, sc := range rep.Scenarios {
		status := "PASS"
		if !(sc.LocalizationOK && sc.LoopbackOK && sc.AlarmOK) {
			status = "FAIL"
		}
		fmt.Printf("\n场景%02d seed=%d 故障=%s [%s]\n", sc.No, sc.Seed, sc.FaultKind, status)
		fmt.Println("  注入：" + sc.FaultDetail)
		fmt.Printf("  告警 got=%v want=%v\n", sc.AlarmGot, sc.AlarmWant)
		for _, line := range sc.Details {
			fmt.Println("  " + line)
		}
	}
	fmt.Println("\n==============================================================")
	if rep.Passed {
		fmt.Println("全部场景通过：追踪/环回定位与制造位置一致，各级别告警条数正确。")
		os.Exit(0)
	}
	fmt.Println("存在失败场景，请检查上面的 FAIL 明细。")
	os.Exit(1)
}

func splitCSV(s string) []string {
	out := []string{}
	cur := ""
	for _, c := range s {
		if c == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(c)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
