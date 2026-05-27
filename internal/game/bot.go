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

// ===== AI 机器人风格 =====

// BotStyle 机器人风格
type BotStyle int

const (
	BotStyleTAG BotStyle = iota // 紧凶型 Tight-Aggressive
	BotStyleLAG                 // 松凶型 Loose-Aggressive
	BotStyleTP                  // 紧被动型 Tight-Passive
)

func (s BotStyle) String() string {
	names := []string{"紧凶型", "松凶型", "紧被动型"}
	if int(s) < len(names) {
		return names[s]
	}
	return "紧凶型"
}

func (s BotStyle) Icon() string {
	icons := []string{"🦅", "🐺", "🐢"}
	if int(s) < len(icons) {
		return icons[s]
	}
	return "🦅"
}

func (s BotStyle) ShortName() string {
	names := []string{"TAG", "LAG", "TP"}
	if int(s) < len(names) {
		return names[s]
	}
	return "TAG"
}

// BotConfig 机器人配置
type BotConfig struct {
	Style       BotStyle `json:"style"`
	Name        string   `json:"name"`
	HandRange   float64  // 起手牌范围宽度 (0-1, 越大越松)
	AggressFreq float64  // 加注频率系数 (越大越凶)
	BluffFreq   float64  // 诈唬频率
}

// DefaultBotConfigs 默认的机器人配置
var DefaultBotConfigs = map[BotStyle]BotConfig{
	BotStyleTAG: {
		Style:       BotStyleTAG,
		HandRange:   0.25, // 只玩前 25% 的起手牌
		AggressFreq: 0.70, // 70% 倾向加注
		BluffFreq:   0.10,
	},
	BotStyleLAG: {
		Style:       BotStyleLAG,
		HandRange:   0.50, // 玩前 50% 的起手牌
		AggressFreq: 0.75, // 75% 倾向加注
		BluffFreq:   0.25,
	},
	BotStyleTP: {
		Style:       BotStyleTP,
		HandRange:   0.20, // 只玩前 20% 的起手牌
		AggressFreq: 0.25, // 只有 25% 倾向加注
		BluffFreq:   0.05,
	},
}

// BotNamePool 机器人名字池
var BotNamePool = []string{
	"AlphaBot", "NeoBot", "Maverick", "Phantom",
	"Viper", "Storm", "Blaze", "Shadow",
	"Thunder", "Frost", "Nova", "Zenith",
}

// ===== 机器人决策引擎 =====

// BotDecision 机器人决策结果
type BotDecision struct {
	Action PlayerAction
	Amount int
	Reason string
}

// LLMBotResponse LLM 返回的 Bot 决策 JSON
type LLMBotResponse struct {
	Action string `json:"action"` // fold/check/call/raise/allin
	Amount int    `json:"amount"` // 加注金额（仅 raise 时需要）
	Reason string `json:"reason"` // 决策原因
}

// BotDecideLLM 通过 LLM 推理做出决策
func BotDecideLLM(ctx context.Context, llmClient *LLMClient, hand []Card, community []Card, numOpponents int, pot int, currentBet int, playerBet int, playerChips int, bigBlind int, config BotConfig) BotDecision {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	// 计算手牌强度（为 LLM 提供数据）
	var strength float64
	if len(community) == 0 {
		strength = preflopHandStrength(hand)
	} else {
		strength = handStrengthPercentile(hand, community, rng)
	}

	// 蒙特卡洛模拟胜率
	simCount := 2000
	winRate, _, _ := monteCarloSimulation(hand, community, numOpponents, simCount, rng)

	callAmount := currentBet - playerBet
	canCheck := callAmount <= 0

	// 底池赔率
	potOdds := 0.0
	if callAmount > 0 && pot > 0 {
		potOdds = float64(pot) / float64(callAmount)
	}

	// 构建 LLM prompt
	handDesc := "未知"
	if len(hand) >= 2 {
		handDesc = fmt.Sprintf("%s%s", cardToString(hand[0]), cardToString(hand[1]))
	}

	communityDesc := "无（翻牌前）"
	if len(community) > 0 {
		cards := make([]string, len(community))
		for i, c := range community {
			cards[i] = cardToString(c)
		}
		communityDesc = strings.Join(cards, " ")
	}

	// 可用操作
	availableActions := ""
	if canCheck {
		availableActions = "check（过牌）, raise（加注）"
	} else {
		availableActions = "fold（弃牌）, call（跟注）, raise（加注）"
	}
	if playerChips <= callAmount {
		availableActions += ", allin（全下）"
	}

	// 风格描述
	styleDesc := ""
	switch config.Style {
	case BotStyleTAG:
		styleDesc = "紧凶型（TAG）：只玩强牌，入池后积极加注施压。起手牌范围窄，但一旦入池就很有攻击性。"
	case BotStyleLAG:
		styleDesc = "松凶型（LAG）：玩更多起手牌，频繁加注和诈唬。利用侵略性制造压力，让对手难以判断你的真实手牌。"
	case BotStyleTP:
		styleDesc = "紧被动型（TP）：只玩强牌，但倾向于跟注而非加注。保守稳健，等待强牌出击。"
	}

	potOddsDesc := "无需跟注"
	if potOdds > 0 {
		potOddsDesc = fmt.Sprintf("%.1f:1（跟注额=%d）", potOdds, callAmount)
	}

	prompt := fmt.Sprintf(`你是一个德州扑克AI机器人，风格是「%s」。%s

当前局面：
- 阶段：%d 张公共牌
- 你的手牌：%s
- 公共牌：%s
- 手牌强度：%.0f%%
- 胜率：%.0f%%
- 底池：%d
- 底池赔率：%s
- 你的筹码：%d
- 大盲：%d
- 对手数量：%d
- 可用操作：%s

请做出最优决策。**必须以纯 JSON 格式回复（不要包含任何其他文字）**：
{"action": "fold/check/call/raise/allin", "amount": 金额数字, "reason": "简短原因"}

注意：
- action 只能是 fold/check/call/raise/allin 之一
- fold 和 check 时 amount 为 0
- call 时 amount 为 %d
- raise 时 amount 为加注额（不含已下注部分），最小为 %d
- allin 时 amount 为 %d`,
		config.Style.String(), styleDesc,
		len(community),
		handDesc,
		communityDesc,
		strength*100,
		winRate*100,
		pot,
		potOddsDesc,
		playerChips,
		bigBlind,
		numOpponents,
		availableActions,
		callAmount,
		bigBlind,
		playerChips,
	)

	// 调用 LLM
	resp, err := llmClient.GeneratePokerSummary(ctx, prompt)
	if err != nil {
		log.Printf("[AI Bot] LLM 调用失败: %v，使用简单兜底策略", err)
		return botFallbackDecision(strength, canCheck, callAmount, playerChips, bigBlind, potOdds)
	}

	// 解析 LLM 响应
	decision := parseBotLLMResponse(resp, canCheck, callAmount, playerChips, bigBlind, currentBet, playerBet)
	if decision != nil {
		return *decision
	}

	log.Printf("[AI Bot] LLM 响应解析失败: %s，使用简单兜底策略", resp)
	return botFallbackDecision(strength, canCheck, callAmount, playerChips, bigBlind, potOdds)
}

// parseBotLLMResponse 解析 LLM 返回的 Bot 决策
func parseBotLLMResponse(text string, canCheck bool, callAmount, playerChips, bigBlind, currentBet, playerBet int) *BotDecision {
	text = strings.TrimSpace(text)

	var resp LLMBotResponse

	// 尝试直接解析
	if err := json.Unmarshal([]byte(text), &resp); err != nil {
		// 尝试从 { } 中提取
		if idx := strings.Index(text, "{"); idx >= 0 {
			if end := strings.LastIndex(text, "}"); end > idx {
				json.Unmarshal([]byte(text[idx:end+1]), &resp)
			}
		}
	}

	if resp.Action == "" {
		return nil
	}

	decision := &BotDecision{Reason: resp.Reason}

	switch strings.ToLower(resp.Action) {
	case "fold":
		if canCheck {
			decision.Action = ActionCheck
			decision.Reason = "（纠正：可以过牌时不弃牌）" + resp.Reason
		} else {
			decision.Action = ActionFold
		}
	case "check":
		if canCheck {
			decision.Action = ActionCheck
		} else {
			decision.Action = ActionCall
			decision.Amount = callAmount
			decision.Reason = "（纠正：需要跟注）" + resp.Reason
		}
	case "call":
		decision.Action = ActionCall
		decision.Amount = callAmount
		if callAmount >= playerChips {
			decision.Action = ActionAllIn
			decision.Amount = playerChips
		}
	case "raise":
		raiseAmount := resp.Amount
		if raiseAmount < bigBlind {
			raiseAmount = bigBlind
		}
		totalNeeded := currentBet + raiseAmount - playerBet
		if totalNeeded >= playerChips {
			decision.Action = ActionAllIn
			decision.Amount = playerChips
		} else {
			decision.Action = ActionRaise
			decision.Amount = raiseAmount
		}
	case "allin":
		decision.Action = ActionAllIn
		decision.Amount = playerChips
	default:
		return nil
	}

	return decision
}

// botFallbackDecision 简单的兜底决策（LLM 不可用时）
func botFallbackDecision(strength float64, canCheck bool, callAmount, playerChips, bigBlind int, potOdds float64) BotDecision {
	if canCheck {
		if strength >= 0.7 {
			return BotDecision{Action: ActionRaise, Amount: bigBlind * 2, Reason: "兜底：强牌加注"}
		}
		return BotDecision{Action: ActionCheck, Reason: "兜底：过牌"}
	}

	if strength >= 0.6 {
		if callAmount >= playerChips {
			return BotDecision{Action: ActionAllIn, Amount: playerChips, Reason: "兜底：强牌全下"}
		}
		return BotDecision{Action: ActionCall, Amount: callAmount, Reason: "兜底：强牌跟注"}
	}

	if strength >= 0.4 && potOdds > 3 {
		return BotDecision{Action: ActionCall, Amount: callAmount, Reason: "兜底：好赔率跟注"}
	}

	return BotDecision{Action: ActionFold, Reason: "兜底：弱牌弃牌"}
}

// ScheduleBotAction 延迟调度机器人行动
// 返回 true 表示已调度，false 表示当前玩家不是机器人
func ScheduleBotAction(g *TexasHoldem, llmClient *LLMClient, doActionCallback func(playerID string, action PlayerAction, amount int) error, broadcastCallback func()) bool {
	g.mu.RLock()
	if !g.RoundStarted || g.Phase == PhaseShowdown || g.Phase == PhaseWaiting {
		g.mu.RUnlock()
		return false
	}

	if g.CurrentIdx < 0 || g.CurrentIdx >= len(g.Players) {
		g.mu.RUnlock()
		return false
	}

	currentPlayer := g.Players[g.CurrentIdx]
	if !currentPlayer.IsBot {
		g.mu.RUnlock()
		return false
	}

	// 收集决策所需的信息
	playerID := currentPlayer.ID
	hand := make([]Card, len(currentPlayer.Hand))
	copy(hand, currentPlayer.Hand)
	community := make([]Card, len(g.Community))
	copy(community, g.Community)

	numOpponents := 0
	for _, p := range g.Players {
		if p.ID != playerID && !p.Folded {
			numOpponents++
		}
	}

	pot := g.Pot
	currentBet := g.CurrentBet
	playerBet := currentPlayer.Bet
	playerChips := currentPlayer.Chips
	bigBlind := g.BigBlind
	botStyle := currentPlayer.BotStyle
	g.mu.RUnlock()

	// 获取机器人配置
	config, ok := DefaultBotConfigs[botStyle]
	if !ok {
		config = DefaultBotConfigs[BotStyleTAG]
	}

	// 延迟 1-3 秒后执行决策
	delay := time.Duration(1000+rand.Intn(2000)) * time.Millisecond
	time.AfterFunc(delay, func() {
		var decision BotDecision

		// 优先使用 LLM 决策
		if llmClient != nil && llmClient.IsEnabled() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			decision = BotDecideLLM(ctx, llmClient, hand, community, numOpponents, pot, currentBet, playerBet, playerChips, bigBlind, config)
		} else {
			// LLM 不可用时使用兜底策略
			rng := rand.New(rand.NewSource(time.Now().UnixNano()))
			var strength float64
			if len(community) == 0 {
				strength = preflopHandStrength(hand)
			} else {
				strength = handStrengthPercentile(hand, community, rng)
			}
			callAmount := currentBet - playerBet
			canCheck := callAmount <= 0
			potOdds := 0.0
			if callAmount > 0 && pot > 0 {
				potOdds = float64(pot) / float64(callAmount)
			}
			decision = botFallbackDecision(strength, canCheck, callAmount, playerChips, bigBlind, potOdds)
		}

		log.Printf("[AI Bot] %s 决策: 基于 %d 张社区牌, pot=%d, action=%s(%d), reason=%s",
			playerID, len(community), pot, decision.Action.String(), decision.Amount, decision.Reason)

		// 执行动作
		if err := doActionCallback(playerID, decision.Action, decision.Amount); err != nil {
			log.Printf("[AI Bot] %s 执行动作失败: %v, 尝试过牌/弃牌", playerID, err)
			if err2 := doActionCallback(playerID, ActionCheck, 0); err2 != nil {
				doActionCallback(playerID, ActionFold, 0)
			}
		}

		// 广播状态
		broadcastCallback()
	})

	return true
}

// GenerateBotName 生成一个唯一的机器人名字
func GenerateBotName(style BotStyle, existingNames map[string]bool) string {
	prefix := style.Icon()
	for i := 0; i < len(BotNamePool); i++ {
		name := fmt.Sprintf("%s %s", prefix, BotNamePool[i])
		if !existingNames[name] {
			return name
		}
	}
	// 所有名字都被占了，加数字后缀
	return fmt.Sprintf("%s Bot-%d", prefix, rand.Intn(100))
}
