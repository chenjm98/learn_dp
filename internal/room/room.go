package room

import (
	"dp/internal/game"
	"fmt"
	"log"
	"sync"

	"github.com/google/uuid"
)

// Room 游戏房间
type Room struct {
	mu sync.RWMutex

	ID         string             `json:"id"`
	Name       string             `json:"name"`
	OwnerID    string             `json:"ownerId"`
	Game       *game.TexasHoldem  `json:"-"`
	Clients    map[string]*Client `json:"-"`
	MaxPlayers int                `json:"maxPlayers"`
	SmallBlind int                `json:"smallBlind"`
	BigBlind   int                `json:"bigBlind"`
	BuyIn      int                `json:"buyIn"`

	// LLM 客户端（用于 AI 机器人决策）
	LLMClient *game.LLMClient `json:"-"`

	// 离开玩家快照缓存（按名字索引，用于恢复筹码）
	LeftPlayers map[string]*game.PlayerSnapshot `json:"-"`

	// 状态变更回调（用于持久化）
	OnStateChange func() `json:"-"`
}

// Client 客户端连接
type Client struct {
	ID       string
	Name     string
	Room     *Room
	SendFunc func(msg map[string]interface{})
}

// RoomManager 房间管理器
type RoomManager struct {
	mu    sync.RWMutex
	Rooms map[string]*Room
}

// NewRoomManager 创建房间管理器
func NewRoomManager() *RoomManager {
	return &RoomManager{
		Rooms: make(map[string]*Room),
	}
}

// CreateRoom 创建新房间
func (rm *RoomManager) CreateRoom(name, ownerID string, smallBlind, bigBlind, buyIn int) *Room {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	room := &Room{
		ID:          uuid.New().String()[:8],
		Name:        name,
		OwnerID:     ownerID,
		Game:        game.NewTexasHoldem(smallBlind, bigBlind),
		Clients:     make(map[string]*Client),
		MaxPlayers:  9,
		SmallBlind:  smallBlind,
		BigBlind:    bigBlind,
		BuyIn:       buyIn,
		LeftPlayers: make(map[string]*game.PlayerSnapshot),
	}

	rm.Rooms[room.ID] = room
	return room
}

// GetRoom 获取房间
func (rm *RoomManager) GetRoom(id string) *Room {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.Rooms[id]
}

// ListRooms 列出所有房间
func (rm *RoomManager) ListRooms() []map[string]interface{} {
	rm.mu.RLock()
	defer rm.mu.RUnlock()

	rooms := make([]map[string]interface{}, 0, len(rm.Rooms))
	for _, r := range rm.Rooms {
		rooms = append(rooms, map[string]interface{}{
			"id":         r.ID,
			"name":       r.Name,
			"players":    len(r.Clients),
			"maxPlayers": r.MaxPlayers,
			"smallBlind": r.SmallBlind,
			"bigBlind":   r.BigBlind,
			"buyIn":      r.BuyIn,
		})
	}
	return rooms
}

// DeleteRoom 删除房间
func (rm *RoomManager) DeleteRoom(id string) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	delete(rm.Rooms, id)
}

// ForEachRoom 安全遍历所有房间
func (rm *RoomManager) ForEachRoom(fn func(r *Room)) {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	for _, r := range rm.Rooms {
		fn(r)
	}
}

// CreateRoomWithID 用指定 ID 创建房间（状态恢复时使用）
func (rm *RoomManager) CreateRoomWithID(id, name, ownerID string, smallBlind, bigBlind, buyIn int) *Room {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	room := &Room{
		ID:          id,
		Name:        name,
		OwnerID:     ownerID,
		Game:        game.NewTexasHoldem(smallBlind, bigBlind),
		Clients:     make(map[string]*Client),
		MaxPlayers:  9,
		SmallBlind:  smallBlind,
		BigBlind:    bigBlind,
		BuyIn:       buyIn,
		LeftPlayers: make(map[string]*game.PlayerSnapshot),
	}

	rm.Rooms[room.ID] = room
	return room
}

// JoinRoom 加入房间
func (r *Room) JoinRoom(client *Client) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.Clients) >= r.MaxPlayers {
		return fmt.Errorf("房间已满")
	}

	r.Clients[client.ID] = client
	client.Room = r

	// 第一个加入的玩家自动成为房主
	if r.OwnerID == "" {
		r.OwnerID = client.ID
	}

	// 检查是否有同名玩家的筹码快照（退出后恢复）
	buyIn := r.BuyIn
	if snapshot, ok := r.LeftPlayers[client.Name]; ok {
		// 恢复筹码和盈亏数据
		err := r.Game.AddPlayer(client.ID, client.Name, snapshot.Chips)
		if err != nil {
			return err
		}
		// 恢复买入记录（需要通过 game 层方法）
		r.Game.RestorePlayerBuyIn(client.ID, snapshot.TotalBuyIn, snapshot.BuyInCount, snapshot.BuyInHistory)
		delete(r.LeftPlayers, client.Name)
		log.Printf("玩家 %s 恢复筹码: Chips=%d, TotalBuyIn=%d", client.Name, snapshot.Chips, snapshot.TotalBuyIn)
	} else {
		// 新玩家，使用默认买入
		err := r.Game.AddPlayer(client.ID, client.Name, buyIn)
		if err != nil {
			return err
		}
	}

	r.broadcastToAll(map[string]interface{}{
		"type":    "player_joined",
		"player":  client.Name,
		"players": len(r.Clients),
	})

	return nil
}

// ReconnectClient 重连客户端（替换已有连接，不新建玩家）
func (r *Room) ReconnectClient(client *Client) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	// 检查该玩家ID是否在游戏中存在
	if !r.Game.HasPlayer(client.ID) {
		return fmt.Errorf("玩家不在游戏中")
	}

	// 替换连接
	r.Clients[client.ID] = client
	client.Room = r

	// 如果该玩家是房主但房主ID被清了，恢复
	if r.OwnerID == "" {
		r.OwnerID = client.ID
	}

	// 清除离线标记（重连成功 = 恢复在线）
	r.Game.SetPlayerOnline(client.ID)

	log.Printf("玩家 %s(%s) 重连成功", client.Name, client.ID)
	return nil
}

// LeaveRoom 离开房间
func (r *Room) LeaveRoom(clientID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	client, ok := r.Clients[clientID]
	if !ok {
		return
	}

	// 保存玩家筹码快照（用于同名恢复）
	snapshot := r.Game.GetPlayerSnapshot(clientID)
	if snapshot != nil {
		r.LeftPlayers[snapshot.Name] = snapshot
		log.Printf("保存玩家 %s 的筹码快照: Chips=%d, TotalBuyIn=%d", snapshot.Name, snapshot.Chips, snapshot.TotalBuyIn)
	}

	delete(r.Clients, clientID)
	r.Game.RemovePlayer(clientID)

	r.broadcastToAll(map[string]interface{}{
		"type":    "player_left",
		"player":  client.Name,
		"players": len(r.Clients),
	})
}

// BroadcastGameState 广播游戏状态
func (r *Room) BroadcastGameState() {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for id, client := range r.Clients {
		state := r.Game.GetGameState(id)
		state["ownerId"] = r.OwnerID
		state["defaultBuyIn"] = r.BuyIn
		state["botCount"] = r.Game.GetBotCount()
		state["humanCount"] = r.Game.CountHumanPlayers()
		client.SendFunc(map[string]interface{}{
			"type":  "game_state",
			"state": state,
		})
	}

	// 广播后检查：如果当前行动者是机器人，调度自动行动
	r.checkAndScheduleBot()
}

// checkAndScheduleBot 检查当前玩家是否为机器人并调度自动行动
func (r *Room) checkAndScheduleBot() {
	game.ScheduleBotAction(r.Game, r.LLMClient,
		func(playerID string, action game.PlayerAction, amount int) error {
			return r.Game.DoAction(playerID, action, amount)
		},
		func() {
			r.BroadcastGameState()
			if r.OnStateChange != nil {
				r.OnStateChange()
			}
		},
	)
}

// BroadcastChat 广播聊天消息
func (r *Room) BroadcastChat(senderName, message string) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	r.broadcastToAll(map[string]interface{}{
		"type":    "chat",
		"sender":  senderName,
		"message": message,
	})
}

// broadcastToAll 向所有客户端广播
func (r *Room) broadcastToAll(msg map[string]interface{}) {
	for _, client := range r.Clients {
		client.SendFunc(msg)
	}
}

// GetClientCount 获取客户端数量
func (r *Room) GetClientCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.Clients)
}

// BroadcastToClients 安全地遍历所有客户端并执行回调
func (r *Room) BroadcastToClients(fn func(id string, client *Client)) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for id, client := range r.Clients {
		fn(id, client)
	}
}

// ForEachLeftPlayer 安全遍历离开玩家快照
func (r *Room) ForEachLeftPlayer(fn func(name string, snap *game.PlayerSnapshot)) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for name, snap := range r.LeftPlayers {
		fn(name, snap)
	}
}

// RestoreLeftPlayer 恢复离开玩家快照（状态恢复时使用）
func (r *Room) RestoreLeftPlayer(name string, snap *game.PlayerSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.LeftPlayers[name] = snap
}

// AddBot 添加 AI 机器人到房间
func (r *Room) AddBot(botID, botName string, style game.BotStyle) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.Clients)+r.Game.GetBotCount() >= r.MaxPlayers {
		return fmt.Errorf("房间已满")
	}

	if err := r.Game.AddBot(botID, botName, r.BuyIn, style); err != nil {
		return err
	}

	// 机器人自动准备
	r.Game.SetReady(botID, true)

	log.Printf("AI 机器人 %s 加入房间 %s, 风格: %s", botName, r.Name, style.String())
	return nil
}

// RemoveBot 从房间移除 AI 机器人
func (r *Room) RemoveBot(botID string) error {
	return r.Game.RemoveBot(botID)
}

// StartNewRound 自动准备所有玩家并开始新一局
// 返回 error 以便告知调用者为什么无法开始
func (r *Room) StartNewRound() error {
	// 自动准备所有有筹码的玩家
	r.Game.AutoReadyAll()

	// 检查有多少玩家有筹码
	readyCount := r.Game.ReadyPlayerCount()
	if readyCount < 2 {
		r.BroadcastGameState()
		return fmt.Errorf("至少需要 2 名有筹码的玩家才能开始游戏（当前: %d 人）", readyCount)
	}

	if !r.Game.CanStart() {
		// 不够人开始，广播当前状态（等待中）
		r.BroadcastGameState()
		return fmt.Errorf("还有玩家未准备")
	}

	if err := r.Game.StartRound(); err != nil {
		log.Printf("自动开始新一局失败: %v", err)
		r.BroadcastGameState()
		return err
	}

	r.BroadcastGameState()
	return nil
}

