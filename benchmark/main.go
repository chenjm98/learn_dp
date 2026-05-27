package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type Config struct {
	ServerURL      string
	NumConnections int
	NumRooms       int
	Duration       time.Duration
	Scenario       string
	RampUpTime     time.Duration
	MsgInterval    time.Duration
}

type Stats struct {
	TotalConnections    int64
	SuccessConnections  int64
	FailedConnections   int64
	TotalMessagesSent   int64
	TotalMessagesRecv   int64
	Errors              int64
	RoomsCreated        int64
	RoomsJoined         int64
	GamesStarted        int64
	ActionsPerformed     int64
	latencies           []time.Duration
	latMu               sync.Mutex
}

func (s *Stats) AddLatency(d time.Duration) {
	s.latMu.Lock()
	s.latencies = append(s.latencies, d)
	s.latMu.Unlock()
}

func (s *Stats) LatencyStats() (min, max, avg, p50, p95, p99 time.Duration) {
	s.latMu.Lock()
	defer s.latMu.Unlock()

	if len(s.latencies) == 0 {
		return
	}

	sorted := make([]time.Duration, len(s.latencies))
	copy(sorted, s.latencies)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	min = sorted[0]
	max = sorted[len(sorted)-1]

	var total time.Duration
	for _, l := range sorted {
		total += l
	}
	avg = total / time.Duration(len(sorted))

	p50 = sorted[len(sorted)*50/100]
	p95 = sorted[len(sorted)*95/100]
	if len(sorted) > 100 {
		p99 = sorted[len(sorted)*99/100]
	} else {
		p99 = max
	}
	return
}

func main() {
	cfg := Config{}
	flag.StringVar(&cfg.ServerURL, "url", "http://120.24.147.53:8080", "服务器地址")
	flag.IntVar(&cfg.NumConnections, "c", 50, "并发连接数")
	flag.IntVar(&cfg.NumRooms, "rooms", 5, "创建房间数")
	flag.DurationVar(&cfg.Duration, "d", 30*time.Second, "压测持续时间")
	flag.StringVar(&cfg.Scenario, "scenario", "all", "压测场景: http, ws-connect, room, game, chat, all")
	flag.DurationVar(&cfg.RampUpTime, "ramp", 5*time.Second, "连接爬坡时间")
	flag.DurationVar(&cfg.MsgInterval, "interval", 500*time.Millisecond, "消息发送间隔")
	flag.Parse()

	fmt.Println("╔═══════════════════════════════════════════════╗")
	fmt.Println("║     🃏  德州扑克 压力测试工具                    ║")
	fmt.Println("╚═══════════════════════════════════════════════╝")
	fmt.Printf("  服务器:     %s\n", cfg.ServerURL)
	fmt.Printf("  并发连接:   %d\n", cfg.NumConnections)
	fmt.Printf("  房间数:     %d\n", cfg.NumRooms)
	fmt.Printf("  持续时间:   %s\n", cfg.Duration)
	fmt.Printf("  压测场景:   %s\n", cfg.Scenario)
	fmt.Printf("  爬坡时间:   %s\n", cfg.RampUpTime)
	fmt.Printf("  消息间隔:   %s\n", cfg.MsgInterval)
	fmt.Println("─────────────────────────────────────────────────")

	stats := &Stats{}

	switch cfg.Scenario {
	case "http":
		runHTTPBenchmark(cfg, stats)
	case "ws-connect":
		runWSConnectBenchmark(cfg, stats)
	case "room":
		runRoomBenchmark(cfg, stats)
	case "game":
		runGameBenchmark(cfg, stats)
	case "chat":
		runChatBenchmark(cfg, stats)
	case "all":
		fmt.Println("\n[1/5] HTTP 端点压测")
		runHTTPBenchmark(cfg, stats)

		fmt.Println("\n[2/5] WebSocket 连接压测")
		runWSConnectBenchmark(cfg, stats)

		fmt.Println("\n[3/5] 房间创建/加入压测")
		runRoomBenchmark(cfg, stats)

		fmt.Println("\n[4/5] 游戏对局压测")
		runGameBenchmark(cfg, stats)

		fmt.Println("\n[5/5] 聊天消息压测")
		runChatBenchmark(cfg, stats)
	default:
		log.Fatalf("未知场景: %s", cfg.Scenario)
	}

	printFinalReport(stats)
}

// ─── HTTP 端点压测 ───

func runHTTPBenchmark(cfg Config, stats *Stats) {
	endpoints := []string{"/health", "/api/rooms", "/"}
	var wg sync.WaitGroup
	done := make(chan struct{})

	go func() {
		time.Sleep(cfg.Duration)
		close(done)
	}()

	for i := 0; i < cfg.NumConnections; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			client := &http.Client{Timeout: 10 * time.Second}
			for {
				select {
				case <-done:
					return
				default:
				}

				ep := endpoints[rand.Intn(len(endpoints))]
				start := time.Now()
				resp, err := client.Get(cfg.ServerURL + ep)
				latency := time.Since(start)

				if err != nil {
					atomic.AddInt64(&stats.Errors, 1)
					continue
				}
				resp.Body.Close()

				atomic.AddInt64(&stats.TotalMessagesSent, 1)
				atomic.AddInt64(&stats.TotalMessagesRecv, 1)
				stats.AddLatency(latency)

				if resp.StatusCode != 200 {
					atomic.AddInt64(&stats.Errors, 1)
				}
			}
		}(i)
	}
	wg.Wait()

	sent := atomic.LoadInt64(&stats.TotalMessagesSent)
	errs := atomic.LoadInt64(&stats.Errors)
	min, max, avg, p50, p95, p99 := stats.LatencyStats()
	fmt.Printf("  HTTP 请求: %d, 错误: %d, QPS: %.0f\n", sent, errs, float64(sent)/cfg.Duration.Seconds())
	fmt.Printf("  延迟 min=%v avg=%v p50=%v p95=%v p99=%v max=%v\n", min, avg, p50, p95, p99, max)

	// 重置计数
	resetStats(stats)
}

// ─── WebSocket 连接压测 ───

func runWSConnectBenchmark(cfg Config, stats *Stats) {
	wsURL := httpToWS(cfg.ServerURL) + "/ws"
	var wg sync.WaitGroup
	conns := make([]*websocket.Conn, 0, cfg.NumConnections)
	var connMu sync.Mutex

	interval := cfg.RampUpTime / time.Duration(cfg.NumConnections)
	if interval < time.Millisecond {
		interval = time.Millisecond
	}

	for i := 0; i < cfg.NumConnections; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			time.Sleep(time.Duration(id) * interval)

			atomic.AddInt64(&stats.TotalConnections, 1)
			start := time.Now()
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			latency := time.Since(start)

			if err != nil {
				atomic.AddInt64(&stats.FailedConnections, 1)
				atomic.AddInt64(&stats.Errors, 1)
				return
			}

			atomic.AddInt64(&stats.SuccessConnections, 1)
			stats.AddLatency(latency)

			connMu.Lock()
			conns = append(conns, conn)
			connMu.Unlock()
		}(i)
	}
	wg.Wait()

	total := atomic.LoadInt64(&stats.TotalConnections)
	success := atomic.LoadInt64(&stats.SuccessConnections)
	failed := atomic.LoadInt64(&stats.FailedConnections)
	min, max, avg, p50, p95, p99 := stats.LatencyStats()

	fmt.Printf("  连接总数: %d, 成功: %d, 失败: %d\n", total, success, failed)
	fmt.Printf("  连接延迟 min=%v avg=%v p50=%v p95=%v p99=%v max=%v\n", min, avg, p50, p95, p99, max)

	// 保持连接一段时间
	fmt.Printf("  保持 %d 个连接 %v ...\n", len(conns), cfg.Duration/2)
	time.Sleep(cfg.Duration / 2)

	// 关闭所有连接
	for _, c := range conns {
		c.Close()
	}
	fmt.Printf("  所有连接已关闭\n")

	resetStats(stats)
}

// ─── 房间操作压测 ───

func runRoomBenchmark(cfg Config, stats *Stats) {
	wsURL := httpToWS(cfg.ServerURL) + "/ws"
	var wg sync.WaitGroup
	done := make(chan struct{})

	roomIDs := make(chan string, cfg.NumRooms*10)

	// 创建房间的 worker
	for i := 0; i < min(cfg.NumConnections/2, 10); i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			if err != nil {
				atomic.AddInt64(&stats.Errors, 1)
				return
			}
			defer conn.Close()

			// 读取响应
			go func() {
				for {
					_, msg, err := conn.ReadMessage()
					if err != nil {
						return
					}
					atomic.AddInt64(&stats.TotalMessagesRecv, 1)
					var resp map[string]interface{}
					if json.Unmarshal(msg, &resp) == nil {
						if resp["type"] == "room_created" {
							if rid, ok := resp["roomId"].(string); ok {
								select {
								case roomIDs <- rid:
								default:
								}
								atomic.AddInt64(&stats.RoomsCreated, 1)
							}
						}
					}
				}
			}()

			for {
				select {
				case <-done:
					return
				default:
				}

				start := time.Now()
				msg := map[string]interface{}{
					"type":       "create_room",
					"roomName":   fmt.Sprintf("压测房间-%d-%d", id, time.Now().UnixNano()%10000),
					"smallBlind": 5,
					"bigBlind":   10,
					"buyIn":      1000,
				}
				data, _ := json.Marshal(msg)
				if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
					atomic.AddInt64(&stats.Errors, 1)
					return
				}
				atomic.AddInt64(&stats.TotalMessagesSent, 1)
				stats.AddLatency(time.Since(start))

				time.Sleep(cfg.MsgInterval)
			}
		}(i)
	}

	// 加入房间的 worker
	for i := 0; i < min(cfg.NumConnections/2, 10); i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			if err != nil {
				atomic.AddInt64(&stats.Errors, 1)
				return
			}
			defer conn.Close()

			go func() {
				for {
					_, msg, err := conn.ReadMessage()
					if err != nil {
						return
					}
					atomic.AddInt64(&stats.TotalMessagesRecv, 1)
					var resp map[string]interface{}
					if json.Unmarshal(msg, &resp) == nil {
						if resp["type"] == "room_joined" {
							atomic.AddInt64(&stats.RoomsJoined, 1)
						}
					}
				}
			}()

			for {
				select {
				case <-done:
					return
				default:
				}

				select {
				case rid := <-roomIDs:
					start := time.Now()
					msg := map[string]interface{}{
						"type":       "join_room",
						"roomId":     rid,
						"playerName": fmt.Sprintf("玩家-%d", id),
					}
					data, _ := json.Marshal(msg)
					if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
						atomic.AddInt64(&stats.Errors, 1)
						return
					}
					atomic.AddInt64(&stats.TotalMessagesSent, 1)
					stats.AddLatency(time.Since(start))
					time.Sleep(cfg.MsgInterval)

					// 离开房间
					leaveMsg := map[string]interface{}{"type": "leave_room"}
					leaveData, _ := json.Marshal(leaveMsg)
					conn.WriteMessage(websocket.TextMessage, leaveData)
					atomic.AddInt64(&stats.TotalMessagesSent, 1)
				case <-done:
					return
				default:
					time.Sleep(100 * time.Millisecond)
				}
			}
		}(i)
	}

	time.Sleep(cfg.Duration)
	close(done)
	wg.Wait()

	sent := atomic.LoadInt64(&stats.TotalMessagesSent)
	recv := atomic.LoadInt64(&stats.TotalMessagesRecv)
	rooms := atomic.LoadInt64(&stats.RoomsCreated)
	joined := atomic.LoadInt64(&stats.RoomsJoined)
	errs := atomic.LoadInt64(&stats.Errors)
	min_, max_, avg, p50, p95, p99 := stats.LatencyStats()

	fmt.Printf("  消息发送: %d, 接收: %d, 错误: %d\n", sent, recv, errs)
	fmt.Printf("  房间创建: %d, 加入: %d\n", rooms, joined)
	fmt.Printf("  延迟 min=%v avg=%v p50=%v p95=%v p99=%v max=%v\n", min_, avg, p50, p95, p99, max_)

	resetStats(stats)
}

// ─── 游戏对局压测 ───

func runGameBenchmark(cfg Config, stats *Stats) {
	wsURL := httpToWS(cfg.ServerURL) + "/ws"
	numGames := cfg.NumRooms

	var wg sync.WaitGroup

	for g := 0; g < numGames; g++ {
		wg.Add(1)
		go func(gameIdx int) {
			defer wg.Done()
			simulateGameSession(wsURL, gameIdx, cfg, stats)
		}(g)
		time.Sleep(200 * time.Millisecond)
	}

	wg.Wait()

	sent := atomic.LoadInt64(&stats.TotalMessagesSent)
	recv := atomic.LoadInt64(&stats.TotalMessagesRecv)
	games := atomic.LoadInt64(&stats.GamesStarted)
	actions := atomic.LoadInt64(&stats.ActionsPerformed)
	errs := atomic.LoadInt64(&stats.Errors)
	min_, max_, avg, p50, p95, p99 := stats.LatencyStats()

	fmt.Printf("  消息发送: %d, 接收: %d, 错误: %d\n", sent, recv, errs)
	fmt.Printf("  游戏开始: %d, 操作执行: %d\n", games, actions)
	fmt.Printf("  延迟 min=%v avg=%v p50=%v p95=%v p99=%v max=%v\n", min_, avg, p50, p95, p99, max_)

	resetStats(stats)
}

type playerConn struct {
	conn     *websocket.Conn
	playerID string
	recvCh   chan map[string]interface{}
}

func simulateGameSession(wsURL string, gameIdx int, cfg Config, stats *Stats) {
	playersPerGame := 3
	players := make([]*playerConn, playersPerGame)

	// 第一个玩家创建房间
	conn0, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		atomic.AddInt64(&stats.Errors, 1)
		log.Printf("[Game %d] 连接失败: %v", gameIdx, err)
		return
	}
	players[0] = &playerConn{conn: conn0, recvCh: make(chan map[string]interface{}, 100)}

	go readMessages(players[0], stats)

	// 创建房间
	sendMsg(players[0].conn, map[string]interface{}{
		"type":       "create_room",
		"roomName":   fmt.Sprintf("压测对局-%d", gameIdx),
		"smallBlind": 5,
		"bigBlind":   10,
		"buyIn":      1000,
	}, stats)

	resp := waitForMsg(players[0].recvCh, "room_created", 5*time.Second)
	if resp == nil {
		log.Printf("[Game %d] 创建房间超时", gameIdx)
		conn0.Close()
		return
	}
	roomID := resp["roomId"].(string)

	// 玩家0加入房间
	sendMsg(players[0].conn, map[string]interface{}{
		"type":       "join_room",
		"roomId":     roomID,
		"playerName": fmt.Sprintf("P0-G%d", gameIdx),
	}, stats)

	resp = waitForMsg(players[0].recvCh, "room_joined", 5*time.Second)
	if resp == nil {
		log.Printf("[Game %d] P0 加入房间超时", gameIdx)
		conn0.Close()
		return
	}
	players[0].playerID, _ = resp["playerId"].(string)

	// 其他玩家连接并加入
	for i := 1; i < playersPerGame; i++ {
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			atomic.AddInt64(&stats.Errors, 1)
			continue
		}
		players[i] = &playerConn{conn: conn, recvCh: make(chan map[string]interface{}, 100)}
		go readMessages(players[i], stats)

		sendMsg(conn, map[string]interface{}{
			"type":       "join_room",
			"roomId":     roomID,
			"playerName": fmt.Sprintf("P%d-G%d", i, gameIdx),
		}, stats)

		resp = waitForMsg(players[i].recvCh, "room_joined", 5*time.Second)
		if resp != nil {
			players[i].playerID, _ = resp["playerId"].(string)
			atomic.AddInt64(&stats.RoomsJoined, 1)
		}

		time.Sleep(100 * time.Millisecond)
	}

	// 所有玩家准备
	for _, p := range players {
		if p == nil || p.conn == nil {
			continue
		}
		sendMsg(p.conn, map[string]interface{}{"type": "ready", "ready": true}, stats)
		time.Sleep(50 * time.Millisecond)
	}

	time.Sleep(200 * time.Millisecond)

	// 房主开始游戏
	start := time.Now()
	sendMsg(players[0].conn, map[string]interface{}{"type": "start_game"}, stats)

	// 等待 game_state
	resp = waitForMsg(players[0].recvCh, "game_state", 5*time.Second)
	if resp != nil {
		stats.AddLatency(time.Since(start))
		atomic.AddInt64(&stats.GamesStarted, 1)
	}

	// 模拟若干轮操作
	rounds := 0
	maxRounds := 20
	for rounds < maxRounds {
		time.Sleep(cfg.MsgInterval)

		for _, p := range players {
			if p == nil || p.conn == nil || p.playerID == "" {
				continue
			}

			action := rand.Intn(3) // 0=fold, 1=check, 2=call
			start := time.Now()
			sendMsg(p.conn, map[string]interface{}{
				"type":   "action",
				"action": action,
				"amount": 0,
			}, stats)
			stats.AddLatency(time.Since(start))
			atomic.AddInt64(&stats.ActionsPerformed, 1)

			time.Sleep(100 * time.Millisecond)
		}
		rounds++
	}

	// 清理连接
	for _, p := range players {
		if p != nil && p.conn != nil {
			p.conn.Close()
		}
	}
}

// ─── 聊天消息压测 ───

func runChatBenchmark(cfg Config, stats *Stats) {
	wsURL := httpToWS(cfg.ServerURL) + "/ws"
	done := make(chan struct{})
	var wg sync.WaitGroup

	// 先创建一个房间
	conn0, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		log.Printf("聊天压测: 连接失败: %v", err)
		return
	}

	recvCh := make(chan map[string]interface{}, 100)
	go func() {
		for {
			_, msg, err := conn0.ReadMessage()
			if err != nil {
				return
			}
			var resp map[string]interface{}
			if json.Unmarshal(msg, &resp) == nil {
				select {
				case recvCh <- resp:
				default:
				}
			}
		}
	}()

	sendMsg(conn0, map[string]interface{}{
		"type":       "create_room",
		"roomName":   "聊天压测房间",
		"smallBlind": 5,
		"bigBlind":   10,
		"buyIn":      1000,
	}, stats)

	resp := waitForMsg(recvCh, "room_created", 5*time.Second)
	if resp == nil {
		log.Printf("聊天压测: 创建房间超时")
		conn0.Close()
		return
	}
	roomID := resp["roomId"].(string)

	sendMsg(conn0, map[string]interface{}{
		"type":       "join_room",
		"roomId":     roomID,
		"playerName": "主持人",
	}, stats)
	waitForMsg(recvCh, "room_joined", 5*time.Second)
	conn0.Close()

	chatMessages := []string{
		"加注！", "我跟", "全下！", "弃牌吧", "不错的手牌",
		"好牌！", "太刺激了", "再来一局", "运气真好", "GG",
	}

	numChatters := min(cfg.NumConnections, 20)
	for i := 0; i < numChatters; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			if err != nil {
				atomic.AddInt64(&stats.Errors, 1)
				return
			}
			defer conn.Close()

			go func() {
				for {
					_, _, err := conn.ReadMessage()
					if err != nil {
						return
					}
					atomic.AddInt64(&stats.TotalMessagesRecv, 1)
				}
			}()

			sendMsg(conn, map[string]interface{}{
				"type":       "join_room",
				"roomId":     roomID,
				"playerName": fmt.Sprintf("聊天者-%d", id),
			}, stats)

			time.Sleep(500 * time.Millisecond)

			for {
				select {
				case <-done:
					return
				default:
				}

				chatMsg := chatMessages[rand.Intn(len(chatMessages))]
				start := time.Now()
				sendMsg(conn, map[string]interface{}{
					"type":    "chat",
					"message": chatMsg,
				}, stats)
				stats.AddLatency(time.Since(start))

				jitter := time.Duration(rand.Intn(int(cfg.MsgInterval)))
				time.Sleep(cfg.MsgInterval/2 + jitter)
			}
		}(i)
	}

	time.Sleep(cfg.Duration)
	close(done)
	wg.Wait()

	sent := atomic.LoadInt64(&stats.TotalMessagesSent)
	recv := atomic.LoadInt64(&stats.TotalMessagesRecv)
	errs := atomic.LoadInt64(&stats.Errors)
	min_, max_, avg, p50, p95, p99 := stats.LatencyStats()

	fmt.Printf("  聊天者: %d, 发送: %d, 接收: %d, 错误: %d\n", numChatters, sent, recv, errs)
	fmt.Printf("  消息吞吐: %.0f msg/s (发) / %.0f msg/s (收)\n",
		float64(sent)/cfg.Duration.Seconds(), float64(recv)/cfg.Duration.Seconds())
	fmt.Printf("  延迟 min=%v avg=%v p50=%v p95=%v p99=%v max=%v\n", min_, avg, p50, p95, p99, max_)

	resetStats(stats)
}

// ─── 工具函数 ───

func sendMsg(conn *websocket.Conn, msg map[string]interface{}, stats *Stats) {
	data, _ := json.Marshal(msg)
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		atomic.AddInt64(&stats.Errors, 1)
		return
	}
	atomic.AddInt64(&stats.TotalMessagesSent, 1)
}

func readMessages(p *playerConn, stats *Stats) {
	for {
		_, msg, err := p.conn.ReadMessage()
		if err != nil {
			return
		}
		atomic.AddInt64(&stats.TotalMessagesRecv, 1)
		var resp map[string]interface{}
		if json.Unmarshal(msg, &resp) == nil {
			select {
			case p.recvCh <- resp:
			default:
			}
		}
	}
}

func waitForMsg(ch chan map[string]interface{}, msgType string, timeout time.Duration) map[string]interface{} {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case msg := <-ch:
			if t, ok := msg["type"].(string); ok && t == msgType {
				return msg
			}
		case <-timer.C:
			return nil
		}
	}
}

func httpToWS(httpURL string) string {
	u, err := url.Parse(httpURL)
	if err != nil {
		return strings.Replace(strings.Replace(httpURL, "https://", "wss://", 1), "http://", "ws://", 1)
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	return u.String()
}

func resetStats(stats *Stats) {
	atomic.StoreInt64(&stats.TotalConnections, 0)
	atomic.StoreInt64(&stats.SuccessConnections, 0)
	atomic.StoreInt64(&stats.FailedConnections, 0)
	atomic.StoreInt64(&stats.TotalMessagesSent, 0)
	atomic.StoreInt64(&stats.TotalMessagesRecv, 0)
	atomic.StoreInt64(&stats.Errors, 0)
	atomic.StoreInt64(&stats.RoomsCreated, 0)
	atomic.StoreInt64(&stats.RoomsJoined, 0)
	atomic.StoreInt64(&stats.GamesStarted, 0)
	atomic.StoreInt64(&stats.ActionsPerformed, 0)
	stats.latMu.Lock()
	stats.latencies = nil
	stats.latMu.Unlock()
}

func printFinalReport(stats *Stats) {
	fmt.Println()
	fmt.Println("╔═══════════════════════════════════════════════╗")
	fmt.Println("║            📊  压测完成                        ║")
	fmt.Println("╚═══════════════════════════════════════════════╝")
	fmt.Println("  所有场景已执行完毕，详细数据见上方各场景输出")
	fmt.Println()
	fmt.Println("  建议关注指标：")
	fmt.Println("  • p95/p99 延迟是否在可接受范围（< 200ms）")
	fmt.Println("  • 错误率是否过高（> 1%）")
	fmt.Println("  • 高并发下 WebSocket 连接成功率")
	fmt.Println("  • 游戏状态广播延迟")
	fmt.Println()
	fmt.Println("  使用示例：")
	fmt.Println("  • 轻度:  go run . -c 20 -rooms 3 -d 15s")
	fmt.Println("  • 中度:  go run . -c 100 -rooms 10 -d 60s")
	fmt.Println("  • 重度:  go run . -c 500 -rooms 50 -d 120s")
	fmt.Println("  • 仅HTTP: go run . -scenario http -c 200 -d 30s")
	fmt.Println("  • 仅WS:  go run . -scenario ws-connect -c 300 -d 30s")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func init() {
	// 只输出到 stderr 避免干扰报告输出
	log.SetOutput(os.Stderr)
}
