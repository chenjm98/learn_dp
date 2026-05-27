package game

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"time"
)

// ===== AI 顾问风格 =====

// AdvisorStyle AI 顾问风格
type AdvisorStyle int

const (
	StyleGTO        AdvisorStyle = iota // GTO 均衡型
	StyleAggressive                     // 激进型
	StyleDefensive                      // 保守型
	StyleExploitive                     // 剥削型
)

func (s AdvisorStyle) String() string {
	names := []string{"均衡大师", "压迫之王", "稳如泰山", "读心专家"}
	if int(s) < len(names) {
		return names[s]
	}
	return "均衡大师"
}

func (s AdvisorStyle) Icon() string {
	icons := []string{"🎯", "🔥", "🛡️", "🎰"}
	if int(s) < len(icons) {
		return icons[s]
	}
	return "🎯"
}

// ===== 分析结果结构 =====

// AnalysisResult AI 分析结果
type AnalysisResult struct {
	HandStrength   float64          `json:"handStrength"`   // 手牌强度百分位 (0-1)
	WinRate        float64          `json:"winRate"`        // 胜率 (0-1)
	TieRate        float64          `json:"tieRate"`        // 平局率 (0-1)
	LoseRate       float64          `json:"loseRate"`       // 败率 (0-1)
	Advice         []ActionAdvice   `json:"advice"`         // 操作建议
	OpponentRanges []OpponentRange  `json:"opponentRanges"` // 对手手牌范围
	PotOdds        float64          `json:"potOdds"`        // 底池赔率
	RequiredEquity float64          `json:"requiredEquity"` // 需要的最低胜率
	Position       string           `json:"position"`       // 位置描述
	PhaseName      string           `json:"phaseName"`      // 当前阶段
	Simulations    int              `json:"simulations"`    // 模拟次数
	StyleName      string           `json:"styleName"`      // 顾问风格名称
	StyleIcon      string           `json:"styleIcon"`      // 顾问风格图标
	Summary        string           `json:"summary"`        // 自然语言建议摘要
	AIEnhanced     bool             `json:"aiEnhanced"`     // 是否为 LLM 增强生成
}

// ActionAdvice 操作建议
type ActionAdvice struct {
	Action     string  `json:"action"`     // 动作名称
	Percentage float64 `json:"percentage"` // 建议频率 (0-100)
	Reason     string  `json:"reason"`     // 建议原因
}

// OpponentRange 对手手牌范围
type OpponentRange struct {
	PlayerID   string  `json:"playerId"`
	PlayerName string  `json:"playerName"`
	RangeDesc  string  `json:"rangeDesc"`  // 范围描述
	RangeWidth float64 `json:"rangeWidth"` // 范围宽度 (0-1, 1=任意两张)
	Strength   string  `json:"strength"`   // 强/中/弱
}

// AnalysisSnapshot 分析所需的游戏快照（只读）
type AnalysisSnapshot struct {
	PlayerHand     []Card
	Community      []Card
	NumOpponents   int
	Pot            int
	CurrentBet     int
	PlayerBet      int
	PlayerChips    int
	Phase          GamePhase
	BigBlind       int
	DealerIdx      int
	PlayerIdx      int
	TotalPlayers   int
	OpponentInfos  []OpponentInfo
}

// OpponentInfo 对手信息（用于范围推断）
type OpponentInfo struct {
	PlayerID   string
	PlayerName string
	Folded     bool
	AllIn      bool
	TotalBet   int
	LastAction string // "raise", "call", "check"
}

// ===== 核心分析函数 =====

// LLMAnalysisResponse LLM 返回的结构化分析结果
type LLMAnalysisResponse struct {
	Summary  string             `json:"summary"`  // 自然语言建议摘要
	Advice   []LLMActionAdvice  `json:"advice"`   // 操作建议
	Ranges   []LLMOpponentRange `json:"ranges"`   // 对手范围推断
}

type LLMActionAdvice struct {
	Action     string  `json:"action"`     // 动作名称：加注/跟注/过牌/弃牌
	Percentage float64 `json:"percentage"` // 建议频率 (0-100)
	Reason     string  `json:"reason"`     // 建议原因
}

type LLMOpponentRange struct {
	PlayerName string  `json:"playerName"`
	RangeDesc  string  `json:"rangeDesc"`  // 范围描述
	RangeWidth float64 `json:"rangeWidth"` // 范围宽度 (0-1)
	Strength   string  `json:"strength"`   // 强牌/中等牌/弱到中等
}

// AnalyzePosition 分析当前局势，完全由 LLM 推理
// llmClient 必须可用，否则返回错误信息
func AnalyzePosition(snap *AnalysisSnapshot, style AdvisorStyle, llmClient *LLMClient) *AnalysisResult {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	result := &AnalysisResult{
		StyleName: style.String(),
		StyleIcon: style.Icon(),
		PhaseName: snap.Phase.String(),
	}

	// 1. 蒙特卡洛胜率模拟（数学计算保留，为 LLM 提供精确数据）
	simCount := 5000
	if snap.Phase == PhasePreFlop {
		simCount = 3000
	}
	winRate, tieRate, loseRate := monteCarloSimulation(snap.PlayerHand, snap.Community, snap.NumOpponents, simCount, rng)
	result.WinRate = winRate
	result.TieRate = tieRate
	result.LoseRate = loseRate
	result.Simulations = simCount

	// 2. 手牌强度百分位（数学计算保留）
	result.HandStrength = handStrengthPercentile(snap.PlayerHand, snap.Community, rng)

	// 3. 底池赔率（数学计算保留）
	callAmount := snap.CurrentBet - snap.PlayerBet
	if callAmount > 0 && snap.Pot > 0 {
		result.PotOdds = float64(snap.Pot) / float64(callAmount)
		result.RequiredEquity = 1.0 / (result.PotOdds + 1.0)
	}

	// 4. 位置分析（基础逻辑保留）
	result.Position = analyzePosition(snap.PlayerIdx, snap.DealerIdx, snap.TotalPlayers)

	// 5. 完全由 LLM 生成：操作建议 + 对手范围 + 自然语言摘要
	if llmClient == nil || !llmClient.IsEnabled() {
		result.Summary = "⚠️ LLM 未配置，无法提供 AI 分析。请在 config.json 中配置 LLM API Key。"
		return result
	}

	llmStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	prompt := BuildFullAnalysisPrompt(result, snap, style)
	llmRespText, err := llmClient.GeneratePokerSummary(ctx, prompt)
	if err != nil {
		log.Printf("[AI] LLM 调用失败: %v", err)
		result.Summary = fmt.Sprintf("⚠️ AI 分析暂时不可用（%v），请稍后再试。", err)
		LogLLMResult("", time.Since(llmStart), false, err)
		return result
	}

	// 解析 LLM 返回的结构化 JSON
	llmResp := parseLLMAnalysisResponse(llmRespText)
	if llmResp != nil {
		result.Summary = llmResp.Summary
		// 将 LLM 的操作建议转为 AnalysisResult 格式
		for _, adv := range llmResp.Advice {
			result.Advice = append(result.Advice, ActionAdvice{
				Action:     adv.Action,
				Percentage: adv.Percentage,
				Reason:     adv.Reason,
			})
		}
		// 将 LLM 的对手范围转为 AnalysisResult 格式
		for i, r := range llmResp.Ranges {
			playerID := ""
			if i < len(snap.OpponentInfos) {
				playerID = snap.OpponentInfos[i].PlayerID
			}
			result.OpponentRanges = append(result.OpponentRanges, OpponentRange{
				PlayerID:   playerID,
				PlayerName: r.PlayerName,
				RangeDesc:  r.RangeDesc,
				RangeWidth: r.RangeWidth,
				Strength:   r.Strength,
			})
		}
	} else {
		// LLM 返回了非 JSON 格式，直接作为摘要使用
		result.Summary = llmRespText
	}

	result.AIEnhanced = true
	LogLLMResult("", time.Since(llmStart), true, nil)

	return result
}

// parseLLMAnalysisResponse 尝试从 LLM 响应文本中解析结构化 JSON
func parseLLMAnalysisResponse(text string) *LLMAnalysisResponse {
	// 尝试找到 JSON 块（LLM 可能在 JSON 前后加了文字）
	text = strings.TrimSpace(text)

	// 尝试直接解析
	var resp LLMAnalysisResponse
	if err := json.Unmarshal([]byte(text), &resp); err == nil && resp.Summary != "" {
		return &resp
	}

	// 尝试从 ```json ``` 代码块中提取
	if idx := strings.Index(text, "```json"); idx >= 0 {
		start := idx + 7
		if end := strings.Index(text[start:], "```"); end >= 0 {
			jsonStr := strings.TrimSpace(text[start : start+end])
			if err := json.Unmarshal([]byte(jsonStr), &resp); err == nil && resp.Summary != "" {
				return &resp
			}
		}
	}

	// 尝试从 { } 中提取
	if idx := strings.Index(text, "{"); idx >= 0 {
		if end := strings.LastIndex(text, "}"); end > idx {
			jsonStr := text[idx : end+1]
			if err := json.Unmarshal([]byte(jsonStr), &resp); err == nil && resp.Summary != "" {
				return &resp
			}
		}
	}

	return nil
}

// ===== 蒙特卡洛胜率模拟 =====

func monteCarloSimulation(hand []Card, community []Card, numOpponents int, simulations int, rng *rand.Rand) (winRate, tieRate, loseRate float64) {
	if len(hand) < 2 || numOpponents < 1 {
		return 0, 0, 1
	}

	// 建立已知牌集合
	known := make(map[string]bool)
	for _, c := range hand {
		known[cardKey(c)] = true
	}
	for _, c := range community {
		known[cardKey(c)] = true
	}

	// 构建剩余牌堆
	remaining := buildRemainingDeck(known)

	wins, ties, losses := 0, 0, 0
	communityNeeded := 5 - len(community)

	for i := 0; i < simulations; i++ {
		// Fisher-Yates 部分洗牌（只需要前 communityNeeded + numOpponents*2 张）
		needed := communityNeeded + numOpponents*2
		shufflePartial(remaining, needed, rng)

		idx := 0

		// 补全公共牌
		simCommunity := make([]Card, len(community), 5)
		copy(simCommunity, community)
		for j := 0; j < communityNeeded; j++ {
			simCommunity = append(simCommunity, remaining[idx])
			idx++
		}

		// 评估自己的手牌
		myResult := EvaluateHand(hand, simCommunity)

		// 评估对手
		bestOpponent := int64(0)
		for o := 0; o < numOpponents; o++ {
			oppHand := []Card{remaining[idx], remaining[idx+1]}
			idx += 2
			oppResult := EvaluateHand(oppHand, simCommunity)
			if oppResult.Score > bestOpponent {
				bestOpponent = oppResult.Score
			}
		}

		// 比较结果
		if myResult.Score > bestOpponent {
			wins++
		} else if myResult.Score == bestOpponent {
			ties++
		} else {
			losses++
		}
	}

	total := float64(simulations)
	return float64(wins) / total, float64(ties) / total, float64(losses) / total
}

// ===== 手牌强度百分位 =====

func handStrengthPercentile(hand []Card, community []Card, rng *rand.Rand) float64 {
	if len(hand) < 2 {
		return 0
	}

	// 翻牌前使用预计算的起手牌强度
	if len(community) == 0 {
		return preflopHandStrength(hand)
	}

	// 翻牌后：模拟随机对手手牌，计算当前手牌赢的比例
	known := make(map[string]bool)
	for _, c := range hand {
		known[cardKey(c)] = true
	}
	for _, c := range community {
		known[cardKey(c)] = true
	}

	remaining := buildRemainingDeck(known)
	myResult := EvaluateHand(hand, community)

	score := 0.0
	sampleSize := 500

	for i := 0; i < sampleSize; i++ {
		shufflePartial(remaining, 2, rng)
		oppResult := EvaluateHand(remaining[:2], community)
		if myResult.Score > oppResult.Score {
			score += 1.0
		} else if myResult.Score == oppResult.Score {
			score += 0.5 // 平局算半赢
		}
	}

	return score / float64(sampleSize)
}

// preflopHandStrength 翻牌前手牌强度估算 (0-1)
// 基于业界标准的起手牌胜率查表，数据来自百万次蒙特卡洛模拟的9人桌全押胜率
func preflopHandStrength(hand []Card) float64 {
	if len(hand) < 2 {
		return 0
	}

	r1, r2 := hand[0].Rank, hand[1].Rank
	if r1 < r2 {
		r1, r2 = r2, r1
	}
	suited := hand[0].Suit == hand[1].Suit
	pair := r1 == r2

	// 构建查表键：对子用 "AA"，同花用 "AKs"，不同花用 "AKo"
	key := ""
	if pair {
		key = rankChar(r1) + rankChar(r2)
	} else if suited {
		key = rankChar(r1) + rankChar(r2) + "s"
	} else {
		key = rankChar(r1) + rankChar(r2) + "o"
	}

	if strength, ok := preflopStrengthTable[key]; ok {
		return strength
	}

	// 兜底：不应该走到这里，但以防万一
	return 0.30
}

// rankChar 把 Rank 转为字符
func rankChar(r Rank) string {
	switch r {
	case Ace:
		return "A"
	case King:
		return "K"
	case Queen:
		return "Q"
	case Jack:
		return "J"
	case Ten:
		return "T"
	default:
		return fmt.Sprintf("%d", int(r))
	}
}

// preflopStrengthTable 169 种起手牌强度表（归一化到 0-1）
// 基于9人桌百万次模拟的全押胜率（equity），已归一化为百分位排名
// 数据参考：Sklansky手牌分组 + PokerStove 模拟胜率
var preflopStrengthTable = map[string]float64{
	// === 对子 ===
	"AA": 0.98, "KK": 0.95, "QQ": 0.91, "JJ": 0.87, "TT": 0.82,
	"99": 0.75, "88": 0.69, "77": 0.63, "66": 0.57, "55": 0.52,
	"44": 0.47, "33": 0.43, "22": 0.39,

	// === 同花牌 (suited) ===
	// A-x suited
	"AKs": 0.93, "AQs": 0.89, "AJs": 0.86, "ATs": 0.83, "A9s": 0.74,
	"A8s": 0.72, "A7s": 0.70, "A6s": 0.68, "A5s": 0.69, "A4s": 0.67,
	"A3s": 0.66, "A2s": 0.64,
	// K-x suited
	"KQs": 0.85, "KJs": 0.81, "KTs": 0.79, "K9s": 0.71, "K8s": 0.65,
	"K7s": 0.63, "K6s": 0.61, "K5s": 0.59, "K4s": 0.57, "K3s": 0.56,
	"K2s": 0.54,
	// Q-x suited
	"QJs": 0.78, "QTs": 0.76, "Q9s": 0.68, "Q8s": 0.62, "Q7s": 0.55,
	"Q6s": 0.54, "Q5s": 0.52, "Q4s": 0.50, "Q3s": 0.49, "Q2s": 0.47,
	// J-x suited
	"JTs": 0.76, "J9s": 0.67, "J8s": 0.61, "J7s": 0.55, "J6s": 0.50,
	"J5s": 0.48, "J4s": 0.46, "J3s": 0.44, "J2s": 0.43,
	// T-x suited
	"T9s": 0.67, "T8s": 0.61, "T7s": 0.55, "T6s": 0.49, "T5s": 0.44,
	"T4s": 0.42, "T3s": 0.41, "T2s": 0.39,
	// 9-x suited
	"98s": 0.60, "97s": 0.55, "96s": 0.49, "95s": 0.43, "94s": 0.38,
	"93s": 0.36, "92s": 0.35,
	// 8-x suited
	"87s": 0.56, "86s": 0.50, "85s": 0.44, "84s": 0.38, "83s": 0.33,
	"82s": 0.32,
	// 7-x suited
	"76s": 0.52, "75s": 0.46, "74s": 0.40, "73s": 0.34, "72s": 0.30,
	// 6-x suited
	"65s": 0.48, "64s": 0.42, "63s": 0.36, "62s": 0.31,
	// 5-x suited
	"54s": 0.46, "53s": 0.40, "52s": 0.34,
	// 4-x suited
	"43s": 0.38, "42s": 0.33,
	// 3-x suited
	"32s": 0.31,

	// === 不同花 (offsuit) ===
	// A-x offsuit
	"AKo": 0.90, "AQo": 0.86, "AJo": 0.82, "ATo": 0.79, "A9o": 0.68,
	"A8o": 0.66, "A7o": 0.64, "A6o": 0.61, "A5o": 0.62, "A4o": 0.60,
	"A3o": 0.58, "A2o": 0.56,
	// K-x offsuit
	"KQo": 0.80, "KJo": 0.77, "KTo": 0.74, "K9o": 0.64, "K8o": 0.58,
	"K7o": 0.55, "K6o": 0.53, "K5o": 0.51, "K4o": 0.49, "K3o": 0.47,
	"K2o": 0.45,
	// Q-x offsuit
	"QJo": 0.73, "QTo": 0.70, "Q9o": 0.61, "Q8o": 0.54, "Q7o": 0.47,
	"Q6o": 0.45, "Q5o": 0.43, "Q4o": 0.41, "Q3o": 0.39, "Q2o": 0.37,
	// J-x offsuit
	"JTo": 0.70, "J9o": 0.60, "J8o": 0.53, "J7o": 0.47, "J6o": 0.41,
	"J5o": 0.39, "J4o": 0.37, "J3o": 0.35, "J2o": 0.33,
	// T-x offsuit
	"T9o": 0.61, "T8o": 0.53, "T7o": 0.47, "T6o": 0.41, "T5o": 0.35,
	"T4o": 0.33, "T3o": 0.31, "T2o": 0.29,
	// 9-x offsuit
	"98o": 0.53, "97o": 0.47, "96o": 0.41, "95o": 0.34, "94o": 0.28,
	"93o": 0.26, "92o": 0.25,
	// 8-x offsuit
	"87o": 0.49, "86o": 0.42, "85o": 0.35, "84o": 0.28, "83o": 0.23,
	"82o": 0.22,
	// 7-x offsuit
	"76o": 0.44, "75o": 0.38, "74o": 0.30, "73o": 0.24, "72o": 0.20,
	// 6-x offsuit
	"65o": 0.40, "64o": 0.33, "63o": 0.27, "62o": 0.22,
	// 5-x offsuit
	"54o": 0.37, "53o": 0.31, "52o": 0.25,
	// 4-x offsuit
	"43o": 0.29, "42o": 0.23,
	// 3-x offsuit
	"32o": 0.22,
}

// ===== 辅助函数 =====

func cardKey(c Card) string {
	return fmt.Sprintf("%d-%d", c.Suit, c.Rank)
}

func buildRemainingDeck(known map[string]bool) []Card {
	remaining := make([]Card, 0, 52-len(known))
	for suit := Spades; suit <= Clubs; suit++ {
		for rank := Two; rank <= Ace; rank++ {
			c := Card{Suit: suit, Rank: rank}
			if !known[cardKey(c)] {
				remaining = append(remaining, c)
			}
		}
	}
	return remaining
}

func shufflePartial(cards []Card, n int, rng *rand.Rand) {
	l := len(cards)
	if n > l {
		n = l
	}
	for i := 0; i < n; i++ {
		j := i + rng.Intn(l-i)
		cards[i], cards[j] = cards[j], cards[i]
	}
}

func analyzePosition(playerIdx, dealerIdx, totalPlayers int) string {
	if totalPlayers <= 2 {
		if playerIdx == dealerIdx {
			return "按钮位(有利)"
		}
		return "大盲位"
	}

	relativePos := (playerIdx - dealerIdx + totalPlayers) % totalPlayers
	switch {
	case relativePos == 0:
		return "按钮位(最有利)"
	case relativePos == 1:
		return "小盲位"
	case relativePos == 2:
		return "大盲位"
	case relativePos <= totalPlayers/3:
		return "前位(不利)"
	case relativePos <= 2*totalPlayers/3:
		return "中位"
	default:
		return "后位(有利)"
	}
}

// ===== 公开的分析入口（供 Room 层调用）=====

// GetAnalysisSnapshot 从游戏引擎获取分析所需的只读快照
func (g *TexasHoldem) GetAnalysisSnapshot(playerID string) *AnalysisSnapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()

	player := g.getPlayer(playerID)
	if player == nil || len(player.Hand) == 0 {
		return nil
	}

	// 统计未弃牌对手数
	opponents := make([]OpponentInfo, 0)
	numOpponents := 0
	for _, p := range g.Players {
		if p.ID == playerID || p.Folded {
			continue
		}
		numOpponents++

		lastAction := ""
		if p.TotalBet > g.BigBlind {
			lastAction = "raise"
		} else if p.TotalBet > 0 {
			lastAction = "call"
		} else {
			lastAction = "check"
		}

		opponents = append(opponents, OpponentInfo{
			PlayerID:   p.ID,
			PlayerName: p.Name,
			Folded:     p.Folded,
			AllIn:      p.AllIn,
			TotalBet:   p.TotalBet,
			LastAction: lastAction,
		})
	}

	playerIdx := -1
	for i, p := range g.Players {
		if p.ID == playerID {
			playerIdx = i
			break
		}
	}

	return &AnalysisSnapshot{
		PlayerHand:    player.Hand,
		Community:     g.Community,
		NumOpponents:  numOpponents,
		Pot:           g.Pot,
		CurrentBet:    g.CurrentBet,
		PlayerBet:     player.Bet,
		PlayerChips:   player.Chips,
		Phase:         g.Phase,
		BigBlind:      g.BigBlind,
		DealerIdx:     g.DealerIdx,
		PlayerIdx:     playerIdx,
		TotalPlayers:  len(g.Players),
		OpponentInfos: opponents,
	}
}
