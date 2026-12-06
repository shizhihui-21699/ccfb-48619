// Command clearserver 启动清分 HTTP 服务：
//
//	clearserver --data ./data --addr :8080 [--mode hybrid]
//	            [--audit-rate 0.2] [--audit-seed 20261207]
//
// 接口：
//
//	GET  /healthz
//	GET  /v1/network
//	POST /v1/trips/clear        单笔通行记录 -> 清分结果
//	POST /v1/daily/run          运行启动载入批次的全日清分（含抽查）
//	GET  /v1/settlement/latest  最近一次日清算报告
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"tollclear/api"
	"tollclear/audit"
	"tollclear/clear"
	"tollclear/ingest"
	"tollclear/reconstruct"
)

func main() {
	dataDir := flag.String("data", "data", "数据目录")
	networkPath := flag.String("network", "", "路网 JSON 路径")
	tripsPath := flag.String("trips", "", "通行记录 JSON 路径")
	addr := flag.String("addr", ":8080", "监听地址")
	mode := flag.String("mode", string(reconstruct.ModeHybrid), "裁决策略 hybrid|suspend|estimate")
	auditRate := flag.Float64("audit-rate", 0.2, "绿通抽查比例")
	auditSeed := flag.Int64("audit-seed", time.Now().Unix(), "抽查种子")
	flag.Parse()

	if *networkPath == "" {
		*networkPath = *dataDir + "/network.json"
	}
	if *tripsPath == "" {
		*tripsPath = *dataDir + "/trips.json"
	}

	net, err := ingest.LoadNetwork(*networkPath)
	if err != nil {
		log.Fatalf("加载路网失败: %v", err)
	}
	trips, err := ingest.LoadTrips(*tripsPath)
	if err != nil {
		log.Fatalf("加载通行记录失败: %v", err)
	}
	svc, err := clear.New(net, reconstruct.Policy{
		Mode:                reconstruct.Mode(*mode),
		ConfidenceThreshold: 0.70,
		DivergenceThreshold: 0.20,
	})
	if err != nil {
		log.Fatalf("构建清分服务失败: %v", err)
	}

	srv := api.New(svc, net, trips, audit.Config{Rate: *auditRate, Seed: *auditSeed})
	log.Printf("清分服务启动: %s | 路网 %s（门架 %d）| 载入车次 %d | 策略 %s",
		*addr, net.Name, svc.Graph().GantryCount(), len(trips), *mode)
	if err := http.ListenAndServe(*addr, srv.Handler()); err != nil {
		log.Fatal(err)
	}
}
