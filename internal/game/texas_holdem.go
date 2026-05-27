package game

import (
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"
)

// GamePhase 游戏阶段
type GamePhase int

const (
	PhaseWaiting  GamePhase = iota // 等待开始
	PhasePreFlop                   // 翻牌前
	PhaseFlop                      // 翻牌
	PhaseTurn                      // 转牌
	PhaseRiver                     // 河牌
	PhaseShowdown                  // 摊牌
)

func (p GamePhase) String() string {
	names := []string{"等待中", "翻牌前", "翻牌", "转牌", "河牌", "摊牌"}
	if int(p) < len(names) {
		return names[p]
	}
	return "未知"
}

// PlayerAction 玩家动作
type PlayerAction int

const (
	ActionFold  PlayerAction = iota // 弃牌
	ActionCheck                     // 过牌
	ActionCall                      // 跟注
	ActionRaise                     // 加注
	ActionAllIn                     // 全下
)

func (a PlayerAction) String() string {
	names := []string{"弃牌", "过牌", "跟注", "加注", "全下"}
	if int(a) < len(names) {
		return names[a]
	}
	return "未知"
}

// BuyInRecord 买入记录
type BuyInRecord struct {
	Amount    int       `json:"amount"`
	Timestamp int64     `json:"timestamp"` // Unix 毫秒
}

// Player 玩家
type Player struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Chips    int    `json:"chips"`
	Bet      int    `json:"bet"`      // 当前轮下注
	TotalBet int    `json:"totalBet"` // 本手总下注
	Hand     []Card `json:"-"`        // 手牌（不广播）
	Folded   bool   `json:"folded"`
	AllIn    bool   `json:"allIn"`
	IsDealer bool   `json:"isDealer"`
	SeatIdx  int    `json:"seatIdx"`
	IsReady  bool   `json:"isReady"`
	Offline  bool   `json:"offline"`  // 离线标记（游戏中断线）

	// AI 机器人字段
	IsBot    bool     `json:"isBot"`    // 是否为 AI 机器人
	BotStyle BotStyle `json:"botStyle"` // 机器人风格

	// 买入记录
	TotalBuyIn  int            `json:"totalBuyIn"`  // 累计买入总额
	BuyInCount  int            `json:"buyInCount"`   // 买入次数
	BuyInHistory []BuyInRecord `json:"-"`            // 买入历史
}

// PlayerSnapshot 玩家快照（用于离开后恢复）
type PlayerSnapshot struct {
	Name       string
	Chips      int
	TotalBuyIn int
	BuyInCount int
	BuyInHistory []BuyInRecord
}

// TexasHoldem 德州扑克游戏引擎
type TexasHoldem struct {
	mu sync.RWMutex

	Players      []*Player `json:"players"`
	Community    []Card    `json:"community"`
	Pot          int       `json:"pot"`
	SidePots     []SidePot `json:"sidePots"`
	Phase        GamePhase `json:"phase"`
	DealerIdx    int       `json:"dealerIdx"`
	CurrentIdx   int       `json:"currentIdx"`
	SmallBlind   int       `json:"smallBlind"`
	BigBlind     int       `json:"bigBlind"`
	MinRaise     int       `json:"minRaise"`
	CurrentBet   int       `json:"currentBet"`
	Deck         *Deck     `json:"-"`
	LastAction     string    `json:"lastAction"`
	LastActorID    string    `json:"lastActorId"`
	RoundStarted   bool     `json:"roundStarted"`
	ActionsInPhase int      `json:"-"` // 当前阶段的行动计数

	// 摊牌亮牌控制
	FoldWin    bool            `json:"foldWin"`    // 弃牌赢（其他人都弃牌了）
	ShownHands map[string]bool `json:"-"`          // 主动亮牌的玩家
	WinnerIDs  []string        `json:"-"`          // 本局赢家 ID 列表

	// 回调（已废弃，保留兼容）
	OnStateChange func()
}

// SidePot 边池
type SidePot struct {
	Amount    int      `json:"amount"`
	PlayerIDs []string `json:"playerIds"`
}

// NewTexasHoldem 创建新游戏
func NewTexasHoldem(smallBlind, bigBlind int) *TexasHoldem {
	return &TexasHoldem{
		Players:    make([]*Player, 0, 9),
		Community:  make([]Card, 0, 5),
		SmallBlind: smallBlind,
		BigBlind:   bigBlind,
		Phase:      PhaseWaiting,
	}
}

// AddPlayer 添加玩家
// 如果游戏正在进行中，新玩家标记为 Folded（旁观当前局，下一局才参与）
func (g *TexasHoldem) AddPlayer(id, name string, chips int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.addPlayer(id, name, chips, false, BotStyleTAG)
}

// AddBot 添加 AI 机器人
func (g *TexasHoldem) AddBot(id, name string, chips int, style BotStyle) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.addPlayer(id, name, chips, true, style)
}

// addPlayer 内部添加玩家方法（不加锁）
func (g *TexasHoldem) addPlayer(id, name string, chips int, isBot bool, botStyle BotStyle) error {

	if len(g.Players) >= 9 {
		return fmt.Errorf("牌桌已满")
	}
	for _, p := range g.Players {
		if p.ID == id {
			return fmt.Errorf("玩家已在牌桌上")
		}
	}

	// 游戏进行中加入的玩家，标记为弃牌状态（旁观当前局）
	folded := false
	if g.RoundStarted && g.Phase != PhaseWaiting {
		folded = true
		log.Printf("游戏进行中，玩家 %s 加入为旁观者，下一局参与", name)
	}

	g.Players = append(g.Players, &Player{
		ID:         id,
		Name:       name,
		Chips:      chips,
		SeatIdx:    len(g.Players),
		Folded:     folded,
		TotalBuyIn: chips,
		BuyInCount: 1,
		IsBot:      isBot,
		BotStyle:   botStyle,
		BuyInHistory: []BuyInRecord{{
			Amount:    chips,
			Timestamp: time.Now().UnixMilli(),
		}},
	})
	if isBot {
		log.Printf("AI 机器人 %s(%s) 加入牌桌, 风格=%s, 筹码=%d", name, id, botStyle.String(), chips)
	}
	return nil
}

// HasPlayer 检查玩家是否在游戏中
func (g *TexasHoldem) HasPlayer(id string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, p := range g.Players {
		if p.ID == id {
			return true
		}
	}
	return false
}

// SetPlayerOnline 清除玩家的离线标记（重连时调用）
func (g *TexasHoldem) SetPlayerOnline(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.Players {
		if p.ID == id {
			if p.Offline {
				p.Offline = false
				log.Printf("玩家 %s(%s) 重连，清除离线标记", p.Name, p.ID)
			}
			return
		}
	}
}

// RemovePlayer 移除玩家
// 游戏进行中：标记为离线+弃牌，不从切片中删除（保持索引稳定）
// 游戏未进行：直接从切片中删除，并修正 DealerIdx
func (g *TexasHoldem) RemovePlayer(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// 游戏进行中（包括摊牌阶段），不直接移除，标记为离线
	if g.RoundStarted && g.Phase != PhaseWaiting {
		for _, p := range g.Players {
			if p.ID == id {
				p.Offline = true
				if !p.Folded {
					p.Folded = true
					log.Printf("玩家 %s 游戏中离线，自动弃牌", p.Name)

					// 如果该玩家是当前行动者，需要推进到下一个玩家
					if g.CurrentIdx >= 0 && g.CurrentIdx < len(g.Players) && g.Players[g.CurrentIdx].ID == id {
						g.LastAction = "弃牌(离线)"
						g.LastActorID = id
						g.ActionsInPhase++

						// 检查是否只剩一个玩家
						if g.countActivePlayers() <= 1 {
							g.resolveWinner()
						} else {
							g.moveToNext()
						}
					}
				}
				return
			}
		}
		return
	}

	// 游戏未进行，直接从切片中删除
	for i, p := range g.Players {
		if p.ID == id {
			g.Players = append(g.Players[:i], g.Players[i+1:]...)
			// 更新座位索引
			for j := i; j < len(g.Players); j++ {
				g.Players[j].SeatIdx = j
			}
			// 修正 DealerIdx
			if len(g.Players) == 0 {
				g.DealerIdx = 0
			} else if i <= g.DealerIdx {
				g.DealerIdx--
				if g.DealerIdx < 0 {
					g.DealerIdx = len(g.Players) - 1
				}
			}
			break
		}
	}
}

// SetReady 设置玩家准备状态
func (g *TexasHoldem) SetReady(playerID string, ready bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, p := range g.Players {
		if p.ID == playerID {
			p.IsReady = ready
			break
		}
	}
}

// CanStart 检查是否可以开始
func (g *TexasHoldem) CanStart() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if len(g.Players) < 2 {
		return false
	}
	readyCount := 0
	for _, p := range g.Players {
		// 跳过筹码为0的玩家，他们无法参与游戏
		if p.Chips <= 0 {
			continue
		}
		if !p.IsReady {
			return false
		}
		readyCount++
	}
	return readyCount >= 2
}

// StartRound 开始新一局
// 注意：调用方需要在调用后手动广播游戏状态
func (g *TexasHoldem) StartRound() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	// 新局开始前清理离线玩家
	g.cleanupOfflinePlayers()

	activePlayers := g.getActivePlayers()
	if len(activePlayers) < 2 {
		return fmt.Errorf("至少需要2名玩家")
	}

	// 重置
	g.Community = make([]Card, 0, 5)
	g.Pot = 0
	g.SidePots = nil
	g.CurrentBet = 0
	g.MinRaise = g.BigBlind
	g.RoundStarted = true
	g.LastAction = ""
	g.LastActorID = ""
	g.FoldWin = false
	g.ShownHands = make(map[string]bool)
	g.WinnerIDs = nil

	// 重置玩家状态
	for _, p := range g.Players {
		p.Hand = nil
		p.Bet = 0
		p.TotalBet = 0
		p.AllIn = false
		p.IsDealer = false
		p.Offline = false
		// 筹码为0的玩家直接标记为弃牌（不参与本局）
		if p.Chips <= 0 {
			p.Folded = true
		} else {
			p.Folded = false
		}
	}

	// 移动庄家位
	g.DealerIdx = g.nextActivePlayerIdx(g.DealerIdx)
	g.Players[g.DealerIdx].IsDealer = true

	// 创建新牌组并洗牌
	g.Deck = NewDeck()
	g.Deck.Shuffle()

	// 记录本局开始时的筹码总额（用于守恒验证）
	totalChips := 0
	for _, p := range g.Players {
		totalChips += p.Chips
	}
	log.Printf("[新局开始] 玩家筹码总额=%d, 玩家数=%d", totalChips, len(activePlayers))
	for _, p := range activePlayers {
		log.Printf("  %s: Chips=%d, TotalBuyIn=%d", p.Name, p.Chips, p.TotalBuyIn)
	}

	// 发手牌
	for _, p := range g.Players {
		if p.Chips > 0 {
			p.Hand = g.Deck.DealN(2)
		}
	}

	// 下盲注（Heads-Up 特殊规则：两人时庄家=小盲，非庄家=大盲）
	var sbIdx, bbIdx int
	if len(activePlayers) == 2 {
		// Heads-Up：庄家是小盲，翻牌前庄家先行动
		sbIdx = g.DealerIdx
		bbIdx = g.nextActivePlayerIdx(g.DealerIdx)
	} else {
		// 多人：庄家左手边是小盲，再左边是大盲
		sbIdx = g.nextActivePlayerIdx(g.DealerIdx)
		bbIdx = g.nextActivePlayerIdx(sbIdx)
	}

	g.placeBet(g.Players[sbIdx], g.SmallBlind)
	g.placeBet(g.Players[bbIdx], g.BigBlind)
	g.CurrentBet = g.BigBlind

	// 检查盲注后是否有人 All-In（筹码不够付盲注的情况）
	if g.Players[sbIdx].Chips == 0 {
		g.Players[sbIdx].AllIn = true
	}
	if g.Players[bbIdx].Chips == 0 {
		g.Players[bbIdx].AllIn = true
	}

	// 设置当前行动玩家
	if len(activePlayers) == 2 {
		// Heads-Up：翻牌前小盲（庄家）先行动
		g.CurrentIdx = sbIdx
	} else {
		// 多人：大盲后面的玩家先行动
		g.CurrentIdx = g.nextActivePlayerIdx(bbIdx)
	}
	g.Phase = PhasePreFlop

	return nil
}

// DoAction 执行玩家动作
// 注意：调用方需要在调用后手动广播游戏状态
func (g *TexasHoldem) DoAction(playerID string, action PlayerAction, amount int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	player := g.getPlayer(playerID)
	if player == nil {
		return fmt.Errorf("玩家不存在")
	}

	if g.Players[g.CurrentIdx].ID != playerID {
		return fmt.Errorf("不是你的回合")
	}

	switch action {
	case ActionFold:
		player.Folded = true
		g.LastAction = "弃牌"

	case ActionCheck:
		if g.CurrentBet > player.Bet {
			return fmt.Errorf("不能过牌，需要跟注 %d", g.CurrentBet-player.Bet)
		}
		g.LastAction = "过牌"

	case ActionCall:
		callAmount := g.CurrentBet - player.Bet
		if callAmount <= 0 {
			return fmt.Errorf("无需跟注")
		}
		if player.Chips <= callAmount {
			// All-in（筹码不够完全跟注）
			allInAmount := player.Chips
			g.placeBet(player, allInAmount)
			player.AllIn = true
			g.LastAction = fmt.Sprintf("全下 %d", allInAmount)
		} else {
			g.placeBet(player, callAmount)
			g.LastAction = fmt.Sprintf("跟注 %d", callAmount)
		}

	case ActionRaise:
		raiseAmount := amount
		if raiseAmount < g.MinRaise {
			raiseAmount = g.MinRaise
		}
		totalBet := g.CurrentBet + raiseAmount
		needed := totalBet - player.Bet
		if player.Chips <= needed {
			allInAmount := player.Chips
			g.placeBet(player, allInAmount)
			player.AllIn = true
			newBet := player.Bet // placeBet 后 player.Bet 已更新
			if newBet > g.CurrentBet {
				g.MinRaise = newBet - g.CurrentBet
				g.CurrentBet = newBet
			}
			g.LastAction = fmt.Sprintf("全下 %d", allInAmount)
		} else {
			g.placeBet(player, needed)
			g.CurrentBet = totalBet
			g.MinRaise = raiseAmount
			g.LastAction = fmt.Sprintf("加注到 %d", totalBet)
		}

	case ActionAllIn:
		allInAmount := player.Chips
		g.placeBet(player, allInAmount)
		player.AllIn = true
		newBet := player.Bet
		if newBet > g.CurrentBet {
			g.MinRaise = newBet - g.CurrentBet
			g.CurrentBet = newBet
		}
		g.LastAction = fmt.Sprintf("全下 %d", allInAmount)
	}

	g.LastActorID = playerID
	g.ActionsInPhase++

	// 检查是否只剩一个玩家
	if g.countActivePlayers() <= 1 {
		g.resolveWinner()
		return nil
	}

	// 移动到下一个玩家
	g.moveToNext()
	return nil
}

// placeBet 下注
func (g *TexasHoldem) placeBet(p *Player, amount int) {
	if amount > p.Chips {
		amount = p.Chips
	}
	p.Chips -= amount
	p.Bet += amount
	p.TotalBet += amount
	g.Pot += amount
}

// moveToNext 移动到下一个行动的玩家
func (g *TexasHoldem) moveToNext() {
	// 找到下一个可行动的玩家
	nextIdx := g.nextActivePlayerIdx(g.CurrentIdx)

	// 检查本轮是否结束：所有活跃且未全下的玩家下注金额相同
	// 且每个人都至少行动过一次（ActionsInPhase >= 可行动人数）
	actionablePlayers := g.countActionablePlayers()

	allBetsEqual := true
	for _, p := range g.Players {
		if !p.Folded && !p.AllIn {
			if p.Bet != g.CurrentBet {
				allBetsEqual = false
				break
			}
		}
	}

	// 轮次完成条件：所有可行动玩家下注一致，且行动次数 >= 可行动玩家数
	if allBetsEqual && g.ActionsInPhase >= actionablePlayers {
		g.advancePhase()
		return
	}

	// 如果没有可行动的玩家了（全部 fold 或 all-in），直接推进
	if actionablePlayers <= 1 && allBetsEqual {
		g.advancePhase()
		return
	}

	g.CurrentIdx = nextIdx
}

// nextActivePlayerIdx 获取下一个活跃玩家索引
func (g *TexasHoldem) nextActivePlayerIdx(from int) int {
	n := len(g.Players)
	for i := 1; i <= n; i++ {
		idx := (from + i) % n
		p := g.Players[idx]
		if !p.Folded && !p.AllIn && p.Chips > 0 && !p.Offline {
			return idx
		}
	}
	return from
}

// countActivePlayers 统计活跃玩家数（未弃牌）
func (g *TexasHoldem) countActivePlayers() int {
	count := 0
	for _, p := range g.Players {
		if !p.Folded {
			count++
		}
	}
	return count
}

// countActionablePlayers 统计可行动玩家数（未弃牌且未全下）
func (g *TexasHoldem) countActionablePlayers() int {
	count := 0
	for _, p := range g.Players {
		if !p.Folded && !p.AllIn {
			count++
		}
	}
	return count
}

// advancePhase 推进游戏阶段
func (g *TexasHoldem) advancePhase() {
	// 重置本轮下注和行动计数
	for _, p := range g.Players {
		p.Bet = 0
	}
	g.CurrentBet = 0
	g.MinRaise = g.BigBlind
	g.ActionsInPhase = 0

	switch g.Phase {
	case PhasePreFlop:
		g.Phase = PhaseFlop
		g.Community = append(g.Community, g.Deck.DealN(3)...)
	case PhaseFlop:
		g.Phase = PhaseTurn
		cards := g.Deck.DealN(1)
		g.Community = append(g.Community, cards...)
	case PhaseTurn:
		g.Phase = PhaseRiver
		cards := g.Deck.DealN(1)
		g.Community = append(g.Community, cards...)
	case PhaseRiver:
		g.Phase = PhaseShowdown
		g.resolveWinner()
		return
	}

	// 如果可行动玩家不足2人，自动推进
	if g.countActionablePlayers() < 2 {
		g.advancePhase()
		return
	}

	// 设置下一轮的起始玩家（庄家后第一个活跃玩家）
	g.CurrentIdx = g.nextActivePlayerIdx(g.DealerIdx)
}

// resolveWinner 计算赢家（支持边池）
//
// 德州扑克 All-In 结算规则：
// 1. 玩家只能赢取每位对手与自己投入相同金额的部分
// 2. 当多人 All-In 且投入金额不同时，需要建立多个边池
// 3. 每个边池只有投入了足够金额的玩家才有资格竞争
//
// 算法：按 TotalBet 从小到大分层，逐层建立边池
func (g *TexasHoldem) resolveWinner() {
	g.Phase = PhaseShowdown
	g.RoundStarted = false

	// 记录结算前各玩家状态（用于筹码守恒检查）
	preChipsTotal := 0
	for _, p := range g.Players {
		preChipsTotal += p.Chips
	}
	potBefore := g.Pot

	// 记录每位玩家本局投入（用于计算净赢）
	playerTotalBets := make(map[string]int)
	for _, p := range g.Players {
		playerTotalBets[p.ID] = p.TotalBet
	}

	// 收集未弃牌的玩家
	activePlayers := make([]*Player, 0)
	for _, p := range g.Players {
		if !p.Folded {
			activePlayers = append(activePlayers, p)
		}
	}

	// 只剩一个玩家（其他人都弃牌了）
	if len(activePlayers) == 1 {
		winner := activePlayers[0]
		netWin := g.Pot - winner.TotalBet
		winner.Chips += g.Pot
		g.FoldWin = true // 标记为弃牌赢
		g.WinnerIDs = []string{winner.ID}
		if netWin > 0 {
			g.LastAction = fmt.Sprintf("%s 赢得 %d 筹码", winner.Name, netWin)
		} else {
			g.LastAction = fmt.Sprintf("%s 收回本金", winner.Name)
		}
		g.SidePots = []SidePot{{
			Amount:    g.Pot,
			PlayerIDs: []string{winner.ID},
		}}
		g.Pot = 0
		g.verifyChipsConservation(preChipsTotal, potBefore)
		return
	}

	// 所有玩家都弃牌了（极端情况：多人同时离线弃牌）
	// 底池退还给最后一个弃牌的玩家（即 LastActorID），如果无法确定则退还给下注最多的
	if len(activePlayers) == 0 {
		var recipient *Player
		// 优先找 LastActorID
		if g.LastActorID != "" {
			recipient = g.getPlayer(g.LastActorID)
		}
		// 如果找不到，选下注最多的玩家（他最后弃牌概率最大）
		if recipient == nil {
			maxBet := 0
			for _, p := range g.Players {
				if p.TotalBet > maxBet {
					maxBet = p.TotalBet
					recipient = p
				}
			}
		}
		// 兜底：选第一个玩家
		if recipient == nil && len(g.Players) > 0 {
			recipient = g.Players[0]
		}
		if recipient != nil {
			recipient.Chips += g.Pot
			g.FoldWin = true
			g.WinnerIDs = []string{recipient.ID}
			g.LastAction = fmt.Sprintf("所有玩家弃牌，%s 收回底池 %d", recipient.Name, g.Pot)
			g.SidePots = []SidePot{{
				Amount:    g.Pot,
				PlayerIDs: []string{recipient.ID},
			}}
			log.Printf("[边池修复] 所有玩家弃牌，底池 %d 退还给 %s", g.Pot, recipient.Name)
		} else {
			log.Printf("[筹码异常!!!] 所有玩家弃牌且无法找到退还对象，底池 %d 丢失", g.Pot)
		}
		g.Pot = 0
		g.verifyChipsConservation(preChipsTotal, potBefore)
		return
	}

	// === 建立边池 ===
	sidePots := g.buildSidePots()
	g.SidePots = sidePots

	// 验证边池总额 == 底池
	sidePotsTotal := 0
	for _, sp := range sidePots {
		sidePotsTotal += sp.Amount
	}
	if sidePotsTotal != g.Pot {
		log.Printf("[筹码异常] 边池总额(%d) != 底池(%d), 差额: %d", sidePotsTotal, g.Pot, g.Pot-sidePotsTotal)
	}

	// === 评估手牌 ===
	type playerResult struct {
		Player *Player
		Result HandResult
	}
	resultMap := make(map[string]playerResult)
	for _, p := range activePlayers {
		result := EvaluateHand(p.Hand, g.Community)
		resultMap[p.ID] = playerResult{Player: p, Result: result}
	}

	// 比牌摊牌：自动将所有未弃牌的玩家标记为已亮牌（摊牌规则要求展示手牌）
	for _, p := range activePlayers {
		g.ShownHands[p.ID] = true
	}

	// === 逐个边池结算 ===
	totalWinMessages := make([]string, 0)
	winnerChipsMap := make(map[string]int) // 记录每人总共赢了多少

	for _, pot := range sidePots {
		// 找出本池中有资格的、未弃牌的参与者
		eligibleResults := make([]playerResult, 0)
		for _, pid := range pot.PlayerIDs {
			if r, ok := resultMap[pid]; ok {
				eligibleResults = append(eligibleResults, r)
			}
		}

		if len(eligibleResults) == 0 {
			// 该边池没有未弃牌的合格玩家 → 将奖金分给所有仍在桌上的活跃玩家
			if len(activePlayers) > 0 {
				share := pot.Amount / len(activePlayers)
				remainder := pot.Amount % len(activePlayers)
				for i, p := range activePlayers {
					extra := 0
					if i == 0 {
						extra = remainder
					}
					won := share + extra
					p.Chips += won
					winnerChipsMap[p.ID] += won
				}
				log.Printf("[边池修复] 边池 %d 无直接竞争者，分配给 %d 名活跃玩家", pot.Amount, len(activePlayers))
			} else {
				log.Printf("[筹码异常] 边池金额 %d 无人竞争且无活跃玩家，将丢失！", pot.Amount)
			}
			continue
		}

		// 找到本池最佳手牌
		bestScore := int64(0)
		var potWinners []*Player
		for _, r := range eligibleResults {
			if r.Result.Score > bestScore {
				bestScore = r.Result.Score
				potWinners = []*Player{r.Player}
			} else if r.Result.Score == bestScore {
				potWinners = append(potWinners, r.Player)
			}
		}

		// 分配本池奖金
		share := pot.Amount / len(potWinners)
		remainder := pot.Amount % len(potWinners)
		for i, w := range potWinners {
			extra := 0
			if i == 0 {
				extra = remainder
			}
			won := share + extra
			w.Chips += won
			winnerChipsMap[w.ID] += won
		}
	}

	// 构建结算消息（显示净赢金额）
	g.WinnerIDs = make([]string, 0, len(winnerChipsMap))
	for id, won := range winnerChipsMap {
		g.WinnerIDs = append(g.WinnerIDs, id)
		p := g.getPlayer(id)
		if p != nil {
			netWin := won - playerTotalBets[id]
			if netWin > 0 {
				totalWinMessages = append(totalWinMessages, fmt.Sprintf("%s 赢得 %d", p.Name, netWin))
			} else if netWin == 0 {
				totalWinMessages = append(totalWinMessages, fmt.Sprintf("%s 收回本金", p.Name))
			} else {
				totalWinMessages = append(totalWinMessages, fmt.Sprintf("%s 亏损 %d", p.Name, -netWin))
			}
		}
	}

	if len(totalWinMessages) == 1 {
		g.LastAction = totalWinMessages[0] + " 筹码"
	} else {
		g.LastAction = ""
		for i, msg := range totalWinMessages {
			if i > 0 {
				g.LastAction += "，"
			}
			g.LastAction += msg
		}
		g.LastAction += " 筹码"
	}

	g.Pot = 0
	g.verifyChipsConservation(preChipsTotal, potBefore)
}

// verifyChipsConservation 验证筹码守恒（结算后所有玩家筹码之和应等于结算前筹码+底池）
func (g *TexasHoldem) verifyChipsConservation(preChipsTotal, potBefore int) {
	postChipsTotal := 0
	for _, p := range g.Players {
		postChipsTotal += p.Chips
	}
	expected := preChipsTotal + potBefore
	if postChipsTotal != expected {
		log.Printf("[筹码异常!!!] 结算前玩家筹码总额=%d, 底池=%d, 预期结算后=%d, 实际=%d, 差额=%d",
			preChipsTotal, potBefore, expected, postChipsTotal, expected-postChipsTotal)
		for _, p := range g.Players {
			log.Printf("  玩家 %s: Chips=%d, TotalBet=%d, TotalBuyIn=%d, Folded=%v, AllIn=%v",
				p.Name, p.Chips, p.TotalBet, p.TotalBuyIn, p.Folded, p.AllIn)
		}
	} else {
		log.Printf("[筹码守恒OK] 结算后玩家筹码总额=%d (底池%d已分配)", postChipsTotal, potBefore)
	}
}

// buildSidePots 根据玩家的 TotalBet 构建边池
//
// 算法原理：
// 1. 收集所有参与下注的玩家（TotalBet > 0），包括已弃牌的
// 2. 按 TotalBet 从小到大排列出不同的投入层级
// 3. 对每个层级，计算该层可以从每人身上收取多少，乘以有资格参与的人数
// 4. 只有未弃牌且投入 >= 该层级的玩家有资格竞争该池
func (g *TexasHoldem) buildSidePots() []SidePot {
	// 收集所有下过注的玩家（包括弃牌的，因为他们的钱也在池中）
	type betPlayer struct {
		Player   *Player
		TotalBet int
	}

	allBettors := make([]betPlayer, 0)
	for _, p := range g.Players {
		if p.TotalBet > 0 {
			allBettors = append(allBettors, betPlayer{Player: p, TotalBet: p.TotalBet})
		}
	}

	if len(allBettors) == 0 {
		return nil
	}

	// 获取所有不同的 TotalBet 级别并排序（去重）
	betLevels := make([]int, 0)
	seen := make(map[int]bool)
	for _, bp := range allBettors {
		if !seen[bp.TotalBet] {
			betLevels = append(betLevels, bp.TotalBet)
			seen[bp.TotalBet] = true
		}
	}
	// 排序
	for i := 0; i < len(betLevels)-1; i++ {
		for j := i + 1; j < len(betLevels); j++ {
			if betLevels[i] > betLevels[j] {
				betLevels[i], betLevels[j] = betLevels[j], betLevels[i]
			}
		}
	}

	sidePots := make([]SidePot, 0)
	prevLevel := 0

	for _, level := range betLevels {
		layerAmount := level - prevLevel // 本层每人贡献的金额
		if layerAmount <= 0 {
			continue
		}

		potAmount := 0
		eligibleIDs := make([]string, 0)

		for _, bp := range allBettors {
			// 该玩家在本层级中能贡献多少
			contribution := bp.TotalBet - prevLevel
			if contribution <= 0 {
				continue // 该玩家在之前的层级已经用完了所有投入
			}
			if contribution > layerAmount {
				contribution = layerAmount
			}
			potAmount += contribution

			// 只有未弃牌的玩家才有资格竞争
			if !bp.Player.Folded {
				eligibleIDs = append(eligibleIDs, bp.Player.ID)
			}
		}

		if potAmount > 0 {
			sidePots = append(sidePots, SidePot{
				Amount:    potAmount,
				PlayerIDs: eligibleIDs,
			})
		}

		prevLevel = level
	}

	// 如果只有一个边池，合并（简单情况）
	return sidePots
}

// GetGameState 获取游戏状态（对特定玩家）
func (g *TexasHoldem) GetGameState(playerID string) map[string]interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()

	players := make([]map[string]interface{}, len(g.Players))
	for i, p := range g.Players {
		pm := map[string]interface{}{
			"id":           p.ID,
			"name":         p.Name,
			"chips":        p.Chips,
			"bet":          p.Bet,
			"totalBet":     p.TotalBet,
			"folded":       p.Folded,
			"allIn":        p.AllIn,
			"isDealer":     p.IsDealer,
			"seatIdx":      p.SeatIdx,
			"isReady":      p.IsReady,
			"offline":      p.Offline,
			"hasCards":     len(p.Hand) > 0,
			"totalBuyIn":   p.TotalBuyIn,
			"buyInCount":   p.BuyInCount,
			"profit":       p.Chips - p.TotalBuyIn,
			"isBot":        p.IsBot,
			"botStyleName": p.BotStyle.String(),
		}
		// 手牌发送逻辑
		if p.ID == playerID {
			// 自己总是能看到自己的牌
			pm["hand"] = CardsToJSON(p.Hand)
		} else if g.Phase == PhaseShowdown && len(p.Hand) > 0 {
			// 摊牌阶段：只有主动亮牌的玩家才展示手牌给其他人
			// 无论是弃牌赢还是比牌赢，都尊重玩家的选择
			if g.ShownHands[p.ID] {
				pm["hand"] = CardsToJSON(p.Hand)
			}
		}
		players[i] = pm
	}

	currentPlayerID := ""
	if g.CurrentIdx >= 0 && g.CurrentIdx < len(g.Players) {
		currentPlayerID = g.Players[g.CurrentIdx].ID
	}

	// 实时计算边池：游戏进行中有 All-In 玩家时也展示边池预览
	currentSidePots := g.SidePots
	if g.RoundStarted && g.Phase != PhaseShowdown && currentSidePots == nil {
		// 检查是否有 All-In 玩家
		hasAllIn := false
		for _, p := range g.Players {
			if p.AllIn {
				hasAllIn = true
				break
			}
		}
		if hasAllIn {
			currentSidePots = g.buildSidePots()
		}
	}

	state := map[string]interface{}{
		"players":         players,
		"community":       CardsToJSON(g.Community),
		"pot":             g.Pot,
		"phase":           g.Phase,
		"phaseName":       g.Phase.String(),
		"dealerIdx":       g.DealerIdx,
		"currentPlayerID": currentPlayerID,
		"smallBlind":      g.SmallBlind,
		"bigBlind":        g.BigBlind,
		"currentBet":      g.CurrentBet,
		"minRaise":        g.MinRaise,
		"lastAction":      g.LastAction,
		"lastActorId":     g.LastActorID,
		"roundStarted":    g.RoundStarted,
		"sidePots":        currentSidePots,
		"foldWin":         g.FoldWin,
		"winnerIds":       g.WinnerIDs,
	}

	// 摊牌阶段
	if g.Phase == PhaseShowdown {
		// 牌力评估：弃牌赢时不发送（没有比牌过程，无需展示牌力）
		if !g.FoldWin {
			evaluations := make([]map[string]interface{}, 0)
			for _, p := range g.Players {
				if len(p.Hand) == 0 {
					continue
				}
				// 对请求者自己：总是展示自己的牌力
				// 对其他人：只有主动亮牌的玩家才展示牌力（保护赢家隐私）
				if p.ID == playerID || g.ShownHands[p.ID] {
					result := EvaluateHand(p.Hand, g.Community)
					evaluations = append(evaluations, map[string]interface{}{
						"playerId": p.ID,
						"name":     p.Name,
						"rankName": result.RankName,
						"score":    result.Score,
					})
				}
			}
			state["evaluations"] = evaluations
		}

		// 发送已亮牌的玩家列表（弃牌赢/比牌赢都需要）
		shownList := make([]string, 0)
		for id := range g.ShownHands {
			shownList = append(shownList, id)
		}
		state["shownHands"] = shownList
	}

	// 添加可用动作
	player := g.getPlayer(playerID)
	if player != nil && currentPlayerID == playerID && g.RoundStarted {
		actions := g.getAvailableActions(player)
		state["availableActions"] = actions
	}

	return state
}

// getAvailableActions 获取可用动作
func (g *TexasHoldem) getAvailableActions(p *Player) []map[string]interface{} {
	actions := make([]map[string]interface{}, 0)

	actions = append(actions, map[string]interface{}{
		"action": ActionFold,
		"name":   "弃牌",
	})

	if g.CurrentBet == p.Bet {
		actions = append(actions, map[string]interface{}{
			"action": ActionCheck,
			"name":   "过牌",
		})
	} else {
		callAmount := g.CurrentBet - p.Bet
		if callAmount >= p.Chips {
			actions = append(actions, map[string]interface{}{
				"action": ActionAllIn,
				"name":   fmt.Sprintf("全下 %d", p.Chips),
				"amount": p.Chips,
			})
		} else {
			actions = append(actions, map[string]interface{}{
				"action": ActionCall,
				"name":   fmt.Sprintf("跟注 %d", callAmount),
				"amount": callAmount,
			})
		}
	}

	// 加注
	minRaiseTotal := g.CurrentBet + g.MinRaise
	raiseNeeded := minRaiseTotal - p.Bet
	if raiseNeeded < p.Chips {
		actions = append(actions, map[string]interface{}{
			"action":   ActionRaise,
			"name":     "加注",
			"minRaise": g.MinRaise,
			"maxRaise": p.Chips - (g.CurrentBet - p.Bet),
		})
	}

	// 全下
	if p.Chips > 0 {
		actions = append(actions, map[string]interface{}{
			"action": ActionAllIn,
			"name":   fmt.Sprintf("全下 %d", p.Chips),
			"amount": p.Chips,
		})
	}

	return actions
}

func (g *TexasHoldem) getPlayer(id string) *Player {
	for _, p := range g.Players {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (g *TexasHoldem) getActivePlayers() []*Player {
	var active []*Player
	for _, p := range g.Players {
		if p.Chips > 0 {
			active = append(active, p)
		}
	}
	return active
}

func (g *TexasHoldem) notify() {
	if g.OnStateChange != nil {
		g.OnStateChange()
	}
}

// IsShowdown 判断当前是否处于摊牌阶段
func (g *TexasHoldem) IsShowdown() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.Phase == PhaseShowdown
}

// IsRoundActive 判断当前是否有一局游戏正在进行中（非等待、非摊牌）
func (g *TexasHoldem) IsRoundActive() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.RoundStarted && g.Phase != PhaseWaiting && g.Phase != PhaseShowdown
}

// IsInProgress 判断当前游戏是否在"不应移除玩家"的状态
// 包括：正在进行的回合 + 摊牌结算中（等待下一局）
func (g *TexasHoldem) IsInProgress() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	// 正在进行中的回合
	if g.RoundStarted && g.Phase != PhaseWaiting {
		return true
	}
	// 摊牌阶段（等待房主点下一局），也不应移除玩家
	if g.Phase == PhaseShowdown {
		return true
	}
	return false
}

// AutoReadyAll 自动将所有有筹码的玩家设为准备状态
func (g *TexasHoldem) AutoReadyAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.Players {
		if p.Chips > 0 {
			p.IsReady = true
		} else {
			p.IsReady = false
		}
	}
}

// ReadyPlayerCount 返回准备好的玩家数量（有筹码且 IsReady）
func (g *TexasHoldem) ReadyPlayerCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	count := 0
	for _, p := range g.Players {
		if p.IsReady && p.Chips > 0 {
			count++
		}
	}
	return count
}

// GetPlayerHand 获取指定玩家手牌
func (g *TexasHoldem) GetPlayerHand(playerID string) []Card {
	g.mu.RLock()
	defer g.mu.RUnlock()
	p := g.getPlayer(playerID)
	if p == nil {
		return nil
	}
	return p.Hand
}

// BuyIn 玩家买入筹码（仅当筹码为 0 且非游戏进行中时允许）
func (g *TexasHoldem) BuyIn(playerID string, amount int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	p := g.getPlayer(playerID)
	if p == nil {
		return fmt.Errorf("玩家不存在")
	}

	if p.Chips > 0 {
		return fmt.Errorf("你还有筹码，无需买入")
	}

	if g.RoundStarted && g.Phase != PhaseWaiting && g.Phase != PhaseShowdown {
		return fmt.Errorf("游戏进行中，请等待本局结束后再买入")
	}

	if amount <= 0 {
		return fmt.Errorf("买入金额必须大于 0")
	}

	p.Chips = amount
	p.TotalBuyIn += amount
	p.BuyInCount++
	p.BuyInHistory = append(p.BuyInHistory, BuyInRecord{
		Amount:    amount,
		Timestamp: time.Now().UnixMilli(),
	})

	// 买入后重置弃牌状态，以便参与下一局
	p.Folded = false
	p.IsReady = false

	return nil
}

// GetPlayerStats 获取玩家的买入统计
func (g *TexasHoldem) GetPlayerStats(playerID string) (chips int, totalBuyIn int, buyInCount int, profit int) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	p := g.getPlayer(playerID)
	if p == nil {
		return 0, 0, 0, 0
	}
	return p.Chips, p.TotalBuyIn, p.BuyInCount, p.Chips - p.TotalBuyIn
}

// GetPlayerSnapshot 获取玩家快照（用于离开时保存筹码数据）
func (g *TexasHoldem) GetPlayerSnapshot(playerID string) *PlayerSnapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()

	p := g.getPlayer(playerID)
	if p == nil {
		return nil
	}
	return &PlayerSnapshot{
		Name:         p.Name,
		Chips:        p.Chips,
		TotalBuyIn:   p.TotalBuyIn,
		BuyInCount:   p.BuyInCount,
		BuyInHistory: p.BuyInHistory,
	}
}

// cleanupOfflinePlayers 清理离线玩家（在局间调用，不加锁，由调用方持锁）
func (g *TexasHoldem) cleanupOfflinePlayers() {
	newPlayers := make([]*Player, 0, len(g.Players))
	removed := 0
	for _, p := range g.Players {
		if p.Offline {
			log.Printf("清理离线玩家: %s", p.Name)
			removed++
			continue
		}
		p.SeatIdx = len(newPlayers)
		newPlayers = append(newPlayers, p)
	}
	if removed > 0 {
		g.Players = newPlayers
		// 修正 DealerIdx
		if len(g.Players) == 0 {
			g.DealerIdx = 0
		} else if g.DealerIdx >= len(g.Players) {
			g.DealerIdx = g.DealerIdx % len(g.Players)
		}
		log.Printf("清理完成，移除 %d 名离线玩家，剩余 %d 名", removed, len(g.Players))
	}
}

// CleanupOfflinePlayers 清理离线玩家（公开方法，带锁）
func (g *TexasHoldem) CleanupOfflinePlayers() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupOfflinePlayers()
}

// RestorePlayerBuyIn 恢复玩家的买入记录（用于退出后重新加入恢复数据）
func (g *TexasHoldem) RestorePlayerBuyIn(playerID string, totalBuyIn int, buyInCount int, buyInHistory []BuyInRecord) {
	g.mu.Lock()
	defer g.mu.Unlock()

	p := g.getPlayer(playerID)
	if p == nil {
		return
	}
	p.TotalBuyIn = totalBuyIn
	p.BuyInCount = buyInCount
	p.BuyInHistory = buyInHistory
}

// ShowHand 玩家主动亮牌（摊牌阶段可用）
func (g *TexasHoldem) ShowHand(playerID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.Phase != PhaseShowdown {
		return fmt.Errorf("当前不在摊牌阶段")
	}

	p := g.getPlayer(playerID)
	if p == nil {
		return fmt.Errorf("玩家不存在")
	}

	if len(p.Hand) == 0 {
		return fmt.Errorf("没有手牌可以展示")
	}

	if g.ShownHands == nil {
		g.ShownHands = make(map[string]bool)
	}
	g.ShownHands[playerID] = true
	log.Printf("玩家 %s 主动亮牌", p.Name)
	return nil
}

// ====== 状态持久化方法 ======

// SnapshotData 游戏引擎快照（与 state 包的类型对应）
type SnapshotData struct {
	Players      []PlayerSnapshotFull `json:"players"`
	Community    []CardSnap           `json:"community"`
	Pot          int                  `json:"pot"`
	SidePots     []SidePotSnap        `json:"sidePots"`
	Phase        int                  `json:"phase"`
	DealerIdx    int                  `json:"dealerIdx"`
	CurrentIdx   int                  `json:"currentIdx"`
	SmallBlind   int                  `json:"smallBlind"`
	BigBlind     int                  `json:"bigBlind"`
	MinRaise     int                  `json:"minRaise"`
	CurrentBet   int                  `json:"currentBet"`
	LastAction   string               `json:"lastAction"`
	LastActorID  string               `json:"lastActorId"`
	RoundStarted bool                 `json:"roundStarted"`
	FoldWin      bool                 `json:"foldWin"`
	ShownHands   []string             `json:"shownHands"`
	WinnerIDs    []string             `json:"winnerIds"`
	ActionsInPhase int                `json:"actionsInPhase"`
	DeckCards    []CardSnap           `json:"deckCards"`
}

type PlayerSnapshotFull struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Chips        int             `json:"chips"`
	Bet          int             `json:"bet"`
	TotalBet     int             `json:"totalBet"`
	Hand         []CardSnap      `json:"hand"`
	Folded       bool            `json:"folded"`
	AllIn        bool            `json:"allIn"`
	IsDealer     bool            `json:"isDealer"`
	SeatIdx      int             `json:"seatIdx"`
	IsReady      bool            `json:"isReady"`
	Offline      bool            `json:"offline"`
	TotalBuyIn   int             `json:"totalBuyIn"`
	BuyInCount   int             `json:"buyInCount"`
	BuyInHistory []BuyInRecord   `json:"buyInHistory"`
	IsBot        bool            `json:"isBot"`
	BotStyle     int             `json:"botStyle"`
}

type CardSnap struct {
	Suit int `json:"suit"`
	Rank int `json:"rank"`
}

type SidePotSnap struct {
	Amount    int      `json:"amount"`
	PlayerIDs []string `json:"playerIds"`
}

// CaptureSnapshot 捕获当前游戏状态快照（供 state 包调用，返回 interface{} 避免循环依赖）
func (g *TexasHoldem) CaptureSnapshot() interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()

	snap := &SnapshotData{
		Pot:            g.Pot,
		Phase:          int(g.Phase),
		DealerIdx:      g.DealerIdx,
		CurrentIdx:     g.CurrentIdx,
		SmallBlind:     g.SmallBlind,
		BigBlind:       g.BigBlind,
		MinRaise:       g.MinRaise,
		CurrentBet:     g.CurrentBet,
		LastAction:     g.LastAction,
		LastActorID:    g.LastActorID,
		RoundStarted:   g.RoundStarted,
		FoldWin:        g.FoldWin,
		ActionsInPhase: g.ActionsInPhase,
	}

	// 序列化玩家
	snap.Players = make([]PlayerSnapshotFull, len(g.Players))
	for i, p := range g.Players {
		hand := make([]CardSnap, len(p.Hand))
		for j, c := range p.Hand {
			hand[j] = CardSnap{Suit: int(c.Suit), Rank: int(c.Rank)}
		}
		buyInHistory := make([]BuyInRecord, len(p.BuyInHistory))
		copy(buyInHistory, p.BuyInHistory)

		snap.Players[i] = PlayerSnapshotFull{
			ID:           p.ID,
			Name:         p.Name,
			Chips:        p.Chips,
			Bet:          p.Bet,
			TotalBet:     p.TotalBet,
			Hand:         hand,
			Folded:       p.Folded,
			AllIn:        p.AllIn,
			IsDealer:     p.IsDealer,
			SeatIdx:      p.SeatIdx,
			IsReady:      p.IsReady,
			Offline:      p.Offline,
			TotalBuyIn:   p.TotalBuyIn,
			BuyInCount:   p.BuyInCount,
			BuyInHistory: buyInHistory,
			IsBot:        p.IsBot,
			BotStyle:     int(p.BotStyle),
		}
	}

	// 序列化公共牌
	snap.Community = make([]CardSnap, len(g.Community))
	for i, c := range g.Community {
		snap.Community[i] = CardSnap{Suit: int(c.Suit), Rank: int(c.Rank)}
	}

	// 序列化边池
	if g.SidePots != nil {
		snap.SidePots = make([]SidePotSnap, len(g.SidePots))
		for i, sp := range g.SidePots {
			ids := make([]string, len(sp.PlayerIDs))
			copy(ids, sp.PlayerIDs)
			snap.SidePots[i] = SidePotSnap{Amount: sp.Amount, PlayerIDs: ids}
		}
	}

	// 序列化已亮牌
	if g.ShownHands != nil {
		snap.ShownHands = make([]string, 0, len(g.ShownHands))
		for id := range g.ShownHands {
			snap.ShownHands = append(snap.ShownHands, id)
		}
	}

	// 序列化赢家 ID
	if g.WinnerIDs != nil {
		snap.WinnerIDs = make([]string, len(g.WinnerIDs))
		copy(snap.WinnerIDs, g.WinnerIDs)
	}

	// 序列化牌组剩余的牌
	if g.Deck != nil {
		snap.DeckCards = make([]CardSnap, len(g.Deck.cards))
		for i, c := range g.Deck.cards {
			snap.DeckCards[i] = CardSnap{Suit: int(c.Suit), Rank: int(c.Rank)}
		}
	}

	return snap
}

// RestoreFromSnapshot 从快照恢复游戏状态（供 state 包调用）
func (g *TexasHoldem) RestoreFromSnapshot(snapInterface interface{}) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// 通过 JSON 转换（简单可靠）
	data, err := json.Marshal(snapInterface)
	if err != nil {
		log.Printf("[恢复失败] JSON marshal: %v", err)
		return
	}

	var snap SnapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		log.Printf("[恢复失败] JSON unmarshal: %v", err)
		return
	}

	// 恢复游戏基本状态
	g.Pot = snap.Pot
	g.Phase = GamePhase(snap.Phase)
	g.DealerIdx = snap.DealerIdx
	g.CurrentIdx = snap.CurrentIdx
	g.SmallBlind = snap.SmallBlind
	g.BigBlind = snap.BigBlind
	g.MinRaise = snap.MinRaise
	g.CurrentBet = snap.CurrentBet
	g.LastAction = snap.LastAction
	g.LastActorID = snap.LastActorID
	g.RoundStarted = snap.RoundStarted
	g.FoldWin = snap.FoldWin
	g.ActionsInPhase = snap.ActionsInPhase

	// 恢复玩家
	g.Players = make([]*Player, len(snap.Players))
	for i, pd := range snap.Players {
		hand := make([]Card, len(pd.Hand))
		for j, c := range pd.Hand {
			hand[j] = Card{Suit: Suit(c.Suit), Rank: Rank(c.Rank)}
		}
		buyInHistory := make([]BuyInRecord, len(pd.BuyInHistory))
		copy(buyInHistory, pd.BuyInHistory)

		g.Players[i] = &Player{
			ID:           pd.ID,
			Name:         pd.Name,
			Chips:        pd.Chips,
			Bet:          pd.Bet,
			TotalBet:     pd.TotalBet,
			Hand:         hand,
			Folded:       pd.Folded,
			AllIn:        pd.AllIn,
			IsDealer:     pd.IsDealer,
			SeatIdx:      pd.SeatIdx,
			IsReady:      pd.IsReady,
			Offline:      pd.Offline,
			TotalBuyIn:   pd.TotalBuyIn,
			BuyInCount:   pd.BuyInCount,
			BuyInHistory: buyInHistory,
			IsBot:        pd.IsBot,
			BotStyle:     BotStyle(pd.BotStyle),
		}
	}

	// 恢复公共牌
	g.Community = make([]Card, len(snap.Community))
	for i, c := range snap.Community {
		g.Community[i] = Card{Suit: Suit(c.Suit), Rank: Rank(c.Rank)}
	}

	// 恢复边池
	if len(snap.SidePots) > 0 {
		g.SidePots = make([]SidePot, len(snap.SidePots))
		for i, sp := range snap.SidePots {
			ids := make([]string, len(sp.PlayerIDs))
			copy(ids, sp.PlayerIDs)
			g.SidePots[i] = SidePot{Amount: sp.Amount, PlayerIDs: ids}
		}
	}

	// 恢复已亮牌
	g.ShownHands = make(map[string]bool)
	for _, id := range snap.ShownHands {
		g.ShownHands[id] = true
	}

	// 恢复赢家 ID
	if len(snap.WinnerIDs) > 0 {
		g.WinnerIDs = make([]string, len(snap.WinnerIDs))
		copy(g.WinnerIDs, snap.WinnerIDs)
	}

	// 恢复牌组
	if len(snap.DeckCards) > 0 {
		g.Deck = &Deck{cards: make([]Card, len(snap.DeckCards))}
		for i, c := range snap.DeckCards {
			g.Deck.cards[i] = Card{Suit: Suit(c.Suit), Rank: Rank(c.Rank)}
		}
	}

	log.Printf("[状态恢复] 游戏引擎恢复完成: %d 玩家, 阶段=%s, 底池=%d",
		len(g.Players), g.Phase.String(), g.Pot)
}

// ===== 机器人辅助方法 =====

// RemoveBot 移除指定 AI 机器人（仅非游戏进行中可操作）
func (g *TexasHoldem) RemoveBot(botID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.RoundStarted && g.Phase != PhaseWaiting {
		return fmt.Errorf("游戏进行中，无法移除机器人")
	}

	for i, p := range g.Players {
		if p.ID == botID && p.IsBot {
			g.Players = append(g.Players[:i], g.Players[i+1:]...)
			// 修正座位索引
			for j := i; j < len(g.Players); j++ {
				g.Players[j].SeatIdx = j
			}
			if len(g.Players) == 0 {
				g.DealerIdx = 0
			} else if i <= g.DealerIdx {
				g.DealerIdx--
				if g.DealerIdx < 0 {
					g.DealerIdx = len(g.Players) - 1
				}
			}
			log.Printf("移除 AI 机器人: %s(%s)", p.Name, botID)
			return nil
		}
	}
	return fmt.Errorf("未找到该机器人")
}

// GetCurrentPlayerID 获取当前行动玩家ID
func (g *TexasHoldem) GetCurrentPlayerID() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.CurrentIdx >= 0 && g.CurrentIdx < len(g.Players) {
		return g.Players[g.CurrentIdx].ID
	}
	return ""
}

// IsCurrentPlayerBot 检查当前行动玩家是否为机器人
func (g *TexasHoldem) IsCurrentPlayerBot() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.CurrentIdx >= 0 && g.CurrentIdx < len(g.Players) {
		return g.Players[g.CurrentIdx].IsBot
	}
	return false
}

// GetBotCount 获取机器人数量
func (g *TexasHoldem) GetBotCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	count := 0
	for _, p := range g.Players {
		if p.IsBot {
			count++
		}
	}
	return count
}

// CountHumanPlayers 统计真人玩家数量
func (g *TexasHoldem) CountHumanPlayers() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	count := 0
	for _, p := range g.Players {
		if !p.IsBot {
			count++
		}
	}
	return count
}

// AutoReadyBots 自动将所有机器人设为准备状态
func (g *TexasHoldem) AutoReadyBots() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.Players {
		if p.IsBot && p.Chips > 0 {
			p.IsReady = true
		}
	}
}
