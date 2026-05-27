package state

import (
	"dp/internal/game"
	"dp/internal/room"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// StateManager 状态管理器：负责游戏状态的持久化和恢复
type StateManager struct {
	filePath     string
	mu           sync.Mutex
	debounceTimer *time.Timer
	debounceDur  time.Duration
}

// NewStateManager 创建状态管理器
func NewStateManager(filePath string) *StateManager {
	return &StateManager{
		filePath:    filePath,
		debounceDur: 200 * time.Millisecond, // 200ms 内合并多次保存
	}
}

// ====== 可序列化的状态快照结构 ======

// GameSnapshot 游戏状态快照
type GameSnapshot struct {
	SaveTime   int64           `json:"saveTime"`
	Rooms      []*RoomSnapshot `json:"rooms"`
}

// RoomSnapshot 房间快照
type RoomSnapshot struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	OwnerID    string `json:"ownerId"`
	MaxPlayers int    `json:"maxPlayers"`
	SmallBlind int    `json:"smallBlind"`
	BigBlind   int    `json:"bigBlind"`
	BuyIn      int    `json:"buyIn"`

	// 游戏引擎状态
	Game *GameEngineSnapshot `json:"game"`

	// 离开玩家快照
	LeftPlayers map[string]*PlayerSnapshotData `json:"leftPlayers"`
}

// GameEngineSnapshot 游戏引擎快照
type GameEngineSnapshot struct {
	Players      []*PlayerData `json:"players"`
	Community    []CardData    `json:"community"`
	Pot          int           `json:"pot"`
	SidePots     []SidePotData `json:"sidePots"`
	Phase        int           `json:"phase"`
	DealerIdx    int           `json:"dealerIdx"`
	CurrentIdx   int           `json:"currentIdx"`
	SmallBlind   int           `json:"smallBlind"`
	BigBlind     int           `json:"bigBlind"`
	MinRaise     int           `json:"minRaise"`
	CurrentBet   int           `json:"currentBet"`
	LastAction   string        `json:"lastAction"`
	LastActorID  string        `json:"lastActorId"`
	RoundStarted bool          `json:"roundStarted"`
	FoldWin      bool          `json:"foldWin"`
	ShownHands   []string      `json:"shownHands"`
	WinnerIDs    []string      `json:"winnerIds"`
	ActionsInPhase int         `json:"actionsInPhase"`

	// 牌组（剩余的牌）
	DeckCards []CardData `json:"deckCards"`
}

// PlayerData 玩家数据
type PlayerData struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Chips        int            `json:"chips"`
	Bet          int            `json:"bet"`
	TotalBet     int            `json:"totalBet"`
	Hand         []CardData     `json:"hand"`
	Folded       bool           `json:"folded"`
	AllIn        bool           `json:"allIn"`
	IsDealer     bool           `json:"isDealer"`
	SeatIdx      int            `json:"seatIdx"`
	IsReady      bool           `json:"isReady"`
	Offline      bool           `json:"offline"`
	TotalBuyIn   int            `json:"totalBuyIn"`
	BuyInCount   int            `json:"buyInCount"`
	BuyInHistory []BuyInData    `json:"buyInHistory"`
	IsBot        bool           `json:"isBot"`
	BotStyle     int            `json:"botStyle"`
}

// CardData 卡牌数据
type CardData struct {
	Suit int `json:"suit"`
	Rank int `json:"rank"`
}

// SidePotData 边池数据
type SidePotData struct {
	Amount    int      `json:"amount"`
	PlayerIDs []string `json:"playerIds"`
}

// BuyInData 买入记录
type BuyInData struct {
	Amount    int   `json:"amount"`
	Timestamp int64 `json:"timestamp"`
}

// PlayerSnapshotData 离开玩家快照
type PlayerSnapshotData struct {
	Name         string      `json:"name"`
	Chips        int         `json:"chips"`
	TotalBuyIn   int         `json:"totalBuyIn"`
	BuyInCount   int         `json:"buyInCount"`
	BuyInHistory []BuyInData `json:"buyInHistory"`
}

// ====== 序列化方法 ======

// SaveState 立即保存状态到文件（原子写入）
func (sm *StateManager) SaveState(rm *room.RoomManager) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	snapshot := sm.captureSnapshot(rm)
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化状态失败: %w", err)
	}

	// 确保目录存在
	dir := filepath.Dir(sm.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}

	// 原子写入：先写临时文件，再重命名
	tmpFile := sm.filePath + ".tmp"
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := os.Rename(tmpFile, sm.filePath); err != nil {
		return fmt.Errorf("重命名文件失败: %w", err)
	}

	return nil
}

// SaveStateDebounced 防抖保存（合并 200ms 内的多次调用）
func (sm *StateManager) SaveStateDebounced(rm *room.RoomManager) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	// 重置 debounce 计时器
	if sm.debounceTimer != nil {
		sm.debounceTimer.Stop()
	}
	sm.debounceTimer = time.AfterFunc(sm.debounceDur, func() {
		if err := sm.SaveState(rm); err != nil {
			log.Printf("[状态持久化] 保存失败: %v", err)
		}
	})
}

// CancelDebounce 取消待执行的 debounce 定时器（优雅关闭前调用）
func (sm *StateManager) CancelDebounce() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.debounceTimer != nil {
		sm.debounceTimer.Stop()
		sm.debounceTimer = nil
	}
}

// captureSnapshot 捕获当前所有房间的快照
func (sm *StateManager) captureSnapshot(rm *room.RoomManager) *GameSnapshot {
	snapshot := &GameSnapshot{
		SaveTime: time.Now().UnixMilli(),
		Rooms:    make([]*RoomSnapshot, 0),
	}

	rm.ForEachRoom(func(r *room.Room) {
		roomSnap := sm.captureRoomSnapshot(r)
		if roomSnap != nil {
			snapshot.Rooms = append(snapshot.Rooms, roomSnap)
		}
	})

	return snapshot
}

// captureRoomSnapshot 捕获单个房间的快照
func (sm *StateManager) captureRoomSnapshot(r *room.Room) *RoomSnapshot {
	roomSnap := &RoomSnapshot{
		ID:         r.ID,
		Name:       r.Name,
		OwnerID:    r.OwnerID,
		MaxPlayers: r.MaxPlayers,
		SmallBlind: r.SmallBlind,
		BigBlind:   r.BigBlind,
		BuyIn:      r.BuyIn,
	}

	// 序列化游戏引擎状态（通过 JSON 转换避免类型断言）
	snapInterface := r.Game.CaptureSnapshot()
	data, err := json.Marshal(snapInterface)
	if err != nil {
		log.Printf("[持久化] 序列化游戏引擎失败: %v", err)
		return roomSnap
	}
	var gameSnap GameEngineSnapshot
	if err := json.Unmarshal(data, &gameSnap); err != nil {
		log.Printf("[持久化] 反序列化游戏引擎失败: %v", err)
		return roomSnap
	}
	roomSnap.Game = &gameSnap

	// 序列化离开玩家快照
	roomSnap.LeftPlayers = make(map[string]*PlayerSnapshotData)
	r.ForEachLeftPlayer(func(name string, snap *game.PlayerSnapshot) {
		buyInHistory := make([]BuyInData, len(snap.BuyInHistory))
		for i, b := range snap.BuyInHistory {
			buyInHistory[i] = BuyInData{Amount: b.Amount, Timestamp: b.Timestamp}
		}
		roomSnap.LeftPlayers[name] = &PlayerSnapshotData{
			Name:         snap.Name,
			Chips:        snap.Chips,
			TotalBuyIn:   snap.TotalBuyIn,
			BuyInCount:   snap.BuyInCount,
			BuyInHistory: buyInHistory,
		}
	})

	return roomSnap
}

// ====== 反序列化 / 恢复方法 ======

// LoadState 从文件加载状态
func (sm *StateManager) LoadState(rm *room.RoomManager) error {
	data, err := os.ReadFile(sm.filePath)
	if err != nil {
		return fmt.Errorf("读取状态文件失败: %w", err)
	}

	var snapshot GameSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("解析状态文件失败: %w", err)
	}

	// 检查保存时间（超过 24 小时的状态不恢复）
	saveAge := time.Since(time.UnixMilli(snapshot.SaveTime))
	if saveAge > 24*time.Hour {
		// 删除过期的状态文件
		os.Remove(sm.filePath)
		return fmt.Errorf("状态文件已过期 (%v)", saveAge)
	}

	log.Printf("[状态恢复] 加载保存于 %v 前的状态，包含 %d 个房间",
		saveAge.Round(time.Second), len(snapshot.Rooms))

	// 恢复每个房间
	restoredRoomIDs := make([]string, 0)
	for _, roomSnap := range snapshot.Rooms {
		sm.restoreRoom(rm, roomSnap)
		restoredRoomIDs = append(restoredRoomIDs, roomSnap.ID)
	}

	// 恢复成功后删除状态文件（防止重复恢复）
	os.Remove(sm.filePath)

	// 启动定时清理：30秒后检查恢复的房间，如果没有在线连接则自动清除
	// 防止僵尸房间（如部署时意外携带的本地状态文件）
	if len(restoredRoomIDs) > 0 {
		go func() {
			time.Sleep(30 * time.Second)
			for _, roomID := range restoredRoomIDs {
				r := rm.GetRoom(roomID)
				if r != nil && r.GetClientCount() == 0 {
					log.Printf("[状态清理] 房间 %s 恢复后30秒无人连接，自动清除", roomID)
					rm.DeleteRoom(roomID)
				}
			}
		}()
	}

	return nil
}

// restoreRoom 恢复单个房间
func (sm *StateManager) restoreRoom(rm *room.RoomManager, snap *RoomSnapshot) {
	if snap.Game == nil || len(snap.Game.Players) == 0 {
		log.Printf("[状态恢复] 跳过空房间: %s", snap.Name)
		return
	}

	// 创建房间
	r := rm.CreateRoomWithID(snap.ID, snap.Name, snap.OwnerID, snap.SmallBlind, snap.BigBlind, snap.BuyIn)
	if r == nil {
		log.Printf("[状态恢复] 创建房间失败: %s", snap.Name)
		return
	}

	// 恢复游戏引擎状态
	r.Game.RestoreFromSnapshot(snap.Game)

	// 恢复离开玩家快照
	for name, pSnap := range snap.LeftPlayers {
		buyInHistory := make([]game.BuyInRecord, len(pSnap.BuyInHistory))
		for i, b := range pSnap.BuyInHistory {
			buyInHistory[i] = game.BuyInRecord{Amount: b.Amount, Timestamp: b.Timestamp}
		}
		r.RestoreLeftPlayer(name, &game.PlayerSnapshot{
			Name:         pSnap.Name,
			Chips:        pSnap.Chips,
			TotalBuyIn:   pSnap.TotalBuyIn,
			BuyInCount:   pSnap.BuyInCount,
			BuyInHistory: buyInHistory,
		})
	}

	log.Printf("[状态恢复] 房间 %s(%s) 已恢复, %d 名玩家, 阶段: %v",
		r.Name, r.ID, len(snap.Game.Players), snap.Game.Phase)
}
