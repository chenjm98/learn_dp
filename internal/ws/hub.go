package ws

import (
	"dp/internal/game"
	"dp/internal/room"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// 重连等待时间：断开连接后等待这段时间再真正移除玩家
const reconnectGracePeriod = 5 * time.Second

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true // 小团队内部使用，允许所有来源
	},
}

// Hub WebSocket中心
type Hub struct {
	RoomManager   *room.RoomManager
	LLMClient     *game.LLMClient  // LLM 客户端（AI 分析和 Bot 决策必需）
	OnStateChange func()           // 状态变更回调（用于持久化）
	connections   map[string]*WSConn
	mu            sync.RWMutex
}

// WSConn WebSocket连接
type WSConn struct {
	conn     *websocket.Conn
	client   *room.Client
	hub      *Hub
	sendChan chan []byte
	mu       sync.Mutex
	closed   bool // sendChan 是否已关闭
	closeMu  sync.Mutex
}

// NewHub 创建WebSocket中心
func NewHub(rm *room.RoomManager) *Hub {
	return &Hub{
		RoomManager: rm,
		connections: make(map[string]*WSConn),
	}
}

// notifyStateChange 通知状态变更（触发持久化）
func (h *Hub) notifyStateChange() {
	if h.OnStateChange != nil {
		h.OnStateChange()
	}
}

// HandleWebSocket 处理WebSocket连接
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket升级失败: %v", err)
		return
	}

	wsConn := &WSConn{
		conn:     conn,
		hub:      h,
		sendChan: make(chan []byte, 256),
	}

	go wsConn.writePump()
	go wsConn.readPump()
}

// readPump 读取消息循环
func (wsc *WSConn) readPump() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC恢复] readPump panic: %v", r)
		}
		wsc.disconnect()
		wsc.conn.Close()
	}()

	for {
		_, message, err := wsc.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("WebSocket错误: %v", err)
			}
			break
		}

		var msg map[string]interface{}
		if err := json.Unmarshal(message, &msg); err != nil {
			log.Printf("JSON解析错误: %v", err)
			continue
		}

		wsc.safeHandleMessage(msg)
	}
}

// writePump 写入消息循环
func (wsc *WSConn) writePump() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC恢复] writePump panic: %v", r)
		}
	}()

	for message := range wsc.sendChan {
		wsc.mu.Lock()
		err := wsc.conn.WriteMessage(websocket.TextMessage, message)
		wsc.mu.Unlock()
		if err != nil {
			log.Printf("写入WebSocket错误: %v", err)
			return
		}
	}
}

// send 发送消息给客户端（并发安全，不会 panic）
func (wsc *WSConn) send(msg map[string]interface{}) {
	wsc.closeMu.Lock()
	if wsc.closed {
		wsc.closeMu.Unlock()
		return // channel 已关闭，静默丢弃
	}
	wsc.closeMu.Unlock()

	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("JSON编码错误: %v", err)
		return
	}
	select {
	case wsc.sendChan <- data:
	default:
		log.Printf("发送通道已满，丢弃消息")
	}
}

// closeSendChan 安全关闭发送通道
func (wsc *WSConn) closeSendChan() {
	wsc.closeMu.Lock()
	defer wsc.closeMu.Unlock()
	if !wsc.closed {
		wsc.closed = true
		close(wsc.sendChan)
	}
}

// handleMessage 处理收到的消息
func (wsc *WSConn) handleMessage(msg map[string]interface{}) {
	msgType, _ := msg["type"].(string)

	switch msgType {
	case "create_room":
		wsc.handleCreateRoom(msg)
	case "join_room":
		wsc.handleJoinRoom(msg)
	case "leave_room":
		wsc.handleLeaveRoom()
	case "list_rooms":
		wsc.handleListRooms()
	case "ready":
		wsc.handleReady(msg)
	case "start_game":
		wsc.handleStartGame()
	case "next_round":
		wsc.handleNextRound()
	case "action":
		wsc.handleAction(msg)
	case "buy_in":
		wsc.handleBuyIn(msg)
	case "show_hand":
		wsc.handleShowHand()
	case "chat":
		wsc.handleChat(msg)
	case "request_analysis":
		wsc.handleRequestAnalysis(msg)
	case "add_bot":
		wsc.handleAddBot(msg)
	case "remove_bot":
		wsc.handleRemoveBot(msg)
	// WebRTC 信令消息
	case "voice_offer":
		wsc.handleVoiceSignal(msg)
	case "voice_answer":
		wsc.handleVoiceSignal(msg)
	case "voice_ice_candidate":
		wsc.handleVoiceSignal(msg)
	case "voice_join":
		wsc.handleVoiceJoin(msg)
	case "voice_leave":
		wsc.handleVoiceLeave(msg)
	default:
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "未知消息类型: " + msgType,
		})
	}
}

// handleCreateRoom 处理创建房间
// 注意：大厅只创建房间，不加入。跳转到游戏页面后由 game.js 发 join_room 加入
func (wsc *WSConn) handleCreateRoom(msg map[string]interface{}) {
	roomName, _ := msg["roomName"].(string)
	if roomName == "" {
		roomName = "房间"
	}

	smallBlind := intFromMsg(msg, "smallBlind", 5)
	bigBlind := intFromMsg(msg, "bigBlind", 10)
	buyIn := intFromMsg(msg, "buyIn", 1000)

	r := wsc.hub.RoomManager.CreateRoom(roomName, "", smallBlind, bigBlind, buyIn)
	r.LLMClient = wsc.hub.LLMClient // 注入 LLM 客户端给 Bot 使用

	wsc.send(map[string]interface{}{
		"type":     "room_created",
		"roomId":   r.ID,
		"roomName": r.Name,
	})
}

// handleJoinRoom 处理加入房间（支持重连）
func (wsc *WSConn) handleJoinRoom(msg map[string]interface{}) {
	roomID, _ := msg["roomId"].(string)
	playerName, _ := msg["playerName"].(string)
	playerID, _ := msg["playerId"].(string) // 重连时传入已有的 playerId
	if playerName == "" {
		playerName = "玩家"
	}

	r := wsc.hub.RoomManager.GetRoom(roomID)
	if r == nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "房间不存在",
		})
		return
	}

	// 尝试重连：如果传了 playerId 且玩家在游戏中存在
	if playerID != "" && r.Game.HasPlayer(playerID) {
		client := &room.Client{
			ID:   playerID,
			Name: playerName,
			SendFunc: func(m map[string]interface{}) {
				wsc.send(m)
			},
		}
		wsc.client = client

		// 移除旧连接映射（如果存在）
		wsc.hub.mu.Lock()
		if oldConn, ok := wsc.hub.connections[playerID]; ok && oldConn != wsc {
			// 安全关闭旧连接的发送通道，防止后续 send on closed channel
			oldConn.client = nil // 防止旧连接断开时执行 LeaveRoom
			oldConn.closeSendChan()
		}
		wsc.hub.connections[playerID] = wsc
		wsc.hub.mu.Unlock()

		if err := r.ReconnectClient(client); err != nil {
			// 重连失败，回退到新建
			log.Printf("重连失败: %v, 回退到新建玩家", err)
		} else {
			// 重连成功
			wsc.send(map[string]interface{}{
				"type":     "room_joined",
				"roomId":   r.ID,
				"roomName": r.Name,
				"playerId": client.ID,
				"ownerId":  r.OwnerID,
			})
			r.BroadcastGameState()
			wsc.hub.notifyStateChange()
			return
		}
	}

	// 新建玩家
	client := &room.Client{
		ID:   generateID(),
		Name: playerName,
		SendFunc: func(m map[string]interface{}) {
			wsc.send(m)
		},
	}
	wsc.client = client

	wsc.hub.mu.Lock()
	wsc.hub.connections[client.ID] = wsc
	wsc.hub.mu.Unlock()

	if err := r.JoinRoom(client); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	wsc.send(map[string]interface{}{
		"type":     "room_joined",
		"roomId":   r.ID,
		"roomName": r.Name,
		"playerId": client.ID,
		"ownerId":  r.OwnerID,
	})

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleLeaveRoom 处理离开房间
func (wsc *WSConn) handleLeaveRoom() {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}
	r := wsc.client.Room
	r.LeaveRoom(wsc.client.ID)

	wsc.hub.mu.Lock()
	delete(wsc.hub.connections, wsc.client.ID)
	wsc.hub.mu.Unlock()

	wsc.client = nil

	wsc.send(map[string]interface{}{
		"type": "room_left",
	})

	if r.GetClientCount() == 0 {
		wsc.hub.RoomManager.DeleteRoom(r.ID)
	} else {
		r.BroadcastGameState()
	}
	wsc.hub.notifyStateChange()
}

// handleListRooms 处理列出房间
func (wsc *WSConn) handleListRooms() {
	rooms := wsc.hub.RoomManager.ListRooms()
	wsc.send(map[string]interface{}{
		"type":  "room_list",
		"rooms": rooms,
	})
}

// handleReady 处理准备
func (wsc *WSConn) handleReady(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}
	ready, _ := msg["ready"].(bool)
	wsc.client.Room.Game.SetReady(wsc.client.ID, ready)
	wsc.client.Room.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleStartGame 处理开始游戏
func (wsc *WSConn) handleStartGame() {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room
	if !r.Game.CanStart() {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "还有玩家未准备",
		})
		return
	}

	if err := r.StartNewRound(); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}
	wsc.hub.notifyStateChange()
}

// handleAction 处理玩家动作
func (wsc *WSConn) handleAction(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	actionType := intFromMsg(msg, "action", -1)
	amount := intFromMsg(msg, "amount", 0)

	r := wsc.client.Room
	err := r.Game.DoAction(
		wsc.client.ID,
		game.PlayerAction(actionType),
		amount,
	)
	if err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleBuyIn 处理玩家买入
func (wsc *WSConn) handleBuyIn(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	amount := intFromMsg(msg, "amount", 0)
	r := wsc.client.Room

	if err := r.Game.BuyIn(wsc.client.ID, amount); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	// 广播买入通知
	r.BroadcastToClients(func(id string, client *room.Client) {
		client.SendFunc(map[string]interface{}{
			"type":    "player_buyin",
			"player":  wsc.client.Name,
			"amount":  amount,
		})
	})

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleNextRound 处理下一局请求（仅房主可操作）
func (wsc *WSConn) handleNextRound() {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room

	// 检查是否为房主
	if r.OwnerID != wsc.client.ID {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "只有房主才能开始下一局",
		})
		return
	}

	// 检查是否在摊牌阶段
	if !r.Game.IsShowdown() {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "当前不在摊牌阶段",
		})
		return
	}

	// 尝试开始新一局
	if err := r.StartNewRound(); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}
	wsc.hub.notifyStateChange()
}

// handleChat 处理聊天
func (wsc *WSConn) handleChat(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}
	message, _ := msg["message"].(string)
	if message != "" {
		wsc.client.Room.BroadcastChat(wsc.client.Name, message)
	}
}

// handleShowHand 处理主动亮牌
func (wsc *WSConn) handleShowHand() {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room
	if err := r.Game.ShowHand(wsc.client.ID); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleRequestAnalysis 处理 AI 分析请求
func (wsc *WSConn) handleRequestAnalysis(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room
	playerID := wsc.client.ID

	// 获取顾问风格（前端传入）
	styleInt := intFromMsg(msg, "style", 0)
	style := game.AdvisorStyle(styleInt)

	// 异步计算分析结果（不阻塞 WebSocket 消息循环）
	go func() {
		startTime := time.Now()

		snap := r.Game.GetAnalysisSnapshot(playerID)
		if snap == nil {
			wsc.send(map[string]interface{}{
				"type":  "analysis_result",
				"error": "无法获取分析数据（可能没有手牌）",
			})
			return
		}

		result := game.AnalyzePosition(snap, style, wsc.hub.LLMClient)

		elapsed := time.Since(startTime).Milliseconds()
		enhancedTag := ""
		if result.AIEnhanced {
			enhancedTag = " [LLM增强]"
		}
		log.Printf("[AI Analysis] 玩家 %s 分析耗时 %dms, 风格=%s%s", playerID, elapsed, style.String(), enhancedTag)

		wsc.send(map[string]interface{}{
			"type":     "analysis_result",
			"analysis": result,
		})
	}()
}

// handleAddBot 处理添加 AI 机器人
func (wsc *WSConn) handleAddBot(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room

	// 只有房主可以添加机器人
	if r.OwnerID != wsc.client.ID {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "只有房主才能添加 AI 对手",
		})
		return
	}

	styleInt := intFromMsg(msg, "style", 0)
	style := game.BotStyle(styleInt)

	// 收集已有的名字
	existingNames := make(map[string]bool)
	// 通过游戏引擎获取所有玩家名字（线程安全）
	gameState := r.Game.GetGameState(wsc.client.ID)
	if players, ok := gameState["players"].([]map[string]interface{}); ok {
		for _, p := range players {
			if name, ok := p["name"].(string); ok {
				existingNames[name] = true
			}
		}
	}

	botName := game.GenerateBotName(style, existingNames)
	botID := generateID()

	if err := r.AddBot(botID, botName, style); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	// 广播机器人加入通知
	r.BroadcastToClients(func(id string, client *room.Client) {
		client.SendFunc(map[string]interface{}{
			"type":    "player_joined",
			"player":  botName,
			"players": r.GetClientCount() + r.Game.GetBotCount(),
			"isBot":   true,
		})
	})

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleRemoveBot 处理移除 AI 机器人
func (wsc *WSConn) handleRemoveBot(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	r := wsc.client.Room

	// 只有房主可以移除机器人
	if r.OwnerID != wsc.client.ID {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "只有房主才能移除 AI 对手",
		})
		return
	}

	botID, _ := msg["botId"].(string)
	if botID == "" {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": "未指定要移除的机器人",
		})
		return
	}

	if err := r.RemoveBot(botID); err != nil {
		wsc.send(map[string]interface{}{
			"type":  "error",
			"error": err.Error(),
		})
		return
	}

	r.BroadcastGameState()
	wsc.hub.notifyStateChange()
}

// handleVoiceJoin 处理加入语音
func (wsc *WSConn) handleVoiceJoin(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}
	// 通知房间内其他玩家有人加入语音（使用 BroadcastToClients 保证并发安全）
	r := wsc.client.Room
	myID := wsc.client.ID
	myName := wsc.client.Name
	r.BroadcastToClients(func(id string, client *room.Client) {
		if id != myID {
			client.SendFunc(map[string]interface{}{
				"type":     "voice_peer_joined",
				"peerId":   myID,
				"peerName": myName,
			})
		}
	})
}

// handleVoiceLeave 处理离开语音
func (wsc *WSConn) handleVoiceLeave(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}
	r := wsc.client.Room
	myID := wsc.client.ID
	myName := wsc.client.Name
	r.BroadcastToClients(func(id string, client *room.Client) {
		if id != myID {
			client.SendFunc(map[string]interface{}{
				"type":     "voice_peer_left",
				"peerId":   myID,
				"peerName": myName,
			})
		}
	})
}

// handleVoiceSignal 处理WebRTC信令
func (wsc *WSConn) handleVoiceSignal(msg map[string]interface{}) {
	if wsc.client == nil || wsc.client.Room == nil {
		return
	}

	targetID, _ := msg["targetId"].(string)
	if targetID == "" {
		return
	}

	wsc.hub.mu.RLock()
	targetConn, ok := wsc.hub.connections[targetID]
	wsc.hub.mu.RUnlock()

	if !ok {
		return
	}

	// 转发信令消息给目标玩家
	msg["fromId"] = wsc.client.ID
	msg["fromName"] = wsc.client.Name
	targetConn.send(msg)
}

// disconnect 断开连接
func (wsc *WSConn) disconnect() {
	if wsc.client == nil {
		// client 为 nil 说明已被重连替换，不执行任何清理
		wsc.closeSendChan()
		return
	}

	if wsc.client.Room != nil {
		r := wsc.client.Room
		clientID := wsc.client.ID
		clientName := wsc.client.Name

		// 检查当前连接是否仍然是该玩家的活跃连接
		wsc.hub.mu.RLock()
		currentConn, exists := wsc.hub.connections[clientID]
		wsc.hub.mu.RUnlock()

		if exists && currentConn == wsc {
			// 当前连接仍是活跃连接
			// 如果游戏正在进行中（包括摊牌阶段），不立即移除，等待重连
			if r.Game.IsInProgress() {
				log.Printf("玩家 %s(%s) 断开连接，游戏进行中，等待 %v 重连...", clientName, clientID, reconnectGracePeriod)
				go wsc.delayedDisconnect(r, clientID)
			} else {
				// 游戏未进行，立即移除
				wsc.performLeave(r, clientID)
			}
		}
		// 如果 currentConn != wsc，说明该玩家已重连，旧连接静默关闭
	}
	wsc.closeSendChan()
}

// delayedDisconnect 延迟断开：等待重连窗口，如果玩家没有重连则真正移除
func (wsc *WSConn) delayedDisconnect(r *room.Room, clientID string) {
	time.Sleep(reconnectGracePeriod)

	// 延迟结束后再次检查：该玩家是否已经重连了（connections 中是否是新的连接）
	wsc.hub.mu.RLock()
	currentConn, exists := wsc.hub.connections[clientID]
	wsc.hub.mu.RUnlock()

	if exists && currentConn != wsc {
		// 玩家已重连（新连接替换了），不移除
		log.Printf("玩家 %s 已重连，取消移除", clientID)
		return
	}

	// 玩家没有重连，真正移除
	log.Printf("玩家 %s 未重连，执行移除", clientID)
	wsc.performLeave(r, clientID)
}

// performLeave 真正执行玩家离开
func (wsc *WSConn) performLeave(r *room.Room, clientID string) {
	r.LeaveRoom(clientID)

	wsc.hub.mu.Lock()
	delete(wsc.hub.connections, clientID)
	wsc.hub.mu.Unlock()

	// 通知其他玩家语音断开
	r.BroadcastToClients(func(id string, client *room.Client) {
		client.SendFunc(map[string]interface{}{
			"type":   "voice_peer_left",
			"peerId": clientID,
		})
	})

	if r.GetClientCount() == 0 {
		wsc.hub.RoomManager.DeleteRoom(r.ID)
	} else {
		r.BroadcastGameState()
	}
	wsc.hub.notifyStateChange()
}

// safeHandleMessage 安全地处理消息，捕获 panic 防止崩溃
func (wsc *WSConn) safeHandleMessage(msg map[string]interface{}) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC恢复] handleMessage panic: %v, 消息类型: %v", r, msg["type"])
			wsc.send(map[string]interface{}{
				"type":  "error",
				"error": "服务器内部错误，请重试",
			})
		}
	}()
	wsc.handleMessage(msg)
}

// 辅助函数
func generateID() string {
	return uuid.New().String()[:12]
}

func intFromMsg(msg map[string]interface{}, key string, defaultVal int) int {
	if v, ok := msg[key].(float64); ok {
		return int(v)
	}
	return defaultVal
}
