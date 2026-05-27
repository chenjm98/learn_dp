package game

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// LLMClient LLM 客户端（OpenAI 兼容 API）
type LLMClient struct {
	APIKey     string
	BaseURL    string // 支持 OpenAI、DeepSeek、Ollama 等
	Model      string
	Timeout    time.Duration
	httpClient *http.Client
	enabled    bool
}

// NewLLMClient 创建 LLM 客户端
func NewLLMClient(apiKey, baseURL, model string) *LLMClient {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	if model == "" {
		model = "gpt-4o-mini"
	}
	timeout := 30 * time.Second // 思考型模型（如 qwen3.5-plus）需要更长时间

	return &LLMClient{
		APIKey:  apiKey,
		BaseURL: strings.TrimRight(baseURL, "/"),
		Model:   model,
		Timeout: timeout,
		httpClient: &http.Client{
			Timeout: timeout + 5*time.Second, // HTTP 超时略长于业务超时
		},
		enabled: apiKey != "",
	}
}

// IsEnabled 是否启用 LLM
func (c *LLMClient) IsEnabled() bool {
	return c != nil && c.enabled
}

// ===== OpenAI Chat Completions API 结构 =====

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	MaxTokens      int           `json:"max_tokens"`
	Temperature    float64       `json:"temperature"`
	EnableThinking *bool         `json:"enable_thinking,omitempty"` // 通义千问：关闭思考模式加速响应
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// GeneratePokerSummary 调用 LLM 生成扑克策略摘要
func (c *LLMClient) GeneratePokerSummary(ctx context.Context, prompt string) (string, error) {
	if !c.IsEnabled() {
		return "", fmt.Errorf("LLM 未启用")
	}

	reqBody := chatRequest{
		Model: c.Model,
		Messages: []chatMessage{
			{
				Role:    "system",
				Content: "你是一个专业的德州扑克AI教练。你需要根据数据分析给出结构化的策略建议。回复必须是纯 JSON 格式，不要包含任何 markdown 标记或额外文字。语气亲切，像真人教练一样。",
			},
			{
				Role:    "user",
				Content: prompt,
			},
		},
		MaxTokens:   500,
		Temperature: 0.7,
	}

	// 对通义千问 qwen3 系列模型关闭思考模式（思考模式会导致响应时间 6s+，关闭后 ~1s）
	if strings.Contains(strings.ToLower(c.Model), "qwen") {
		disableThinking := false
		reqBody.EnableThinking = &disableThinking
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("JSON 编码失败: %w", err)
	}

	url := c.BaseURL + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" && c.APIKey != "dummy" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("HTTP 请求失败: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取响应失败: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API 返回 %d: %s", resp.StatusCode, string(respBytes))
	}

	var chatResp chatResponse
	if err := json.Unmarshal(respBytes, &chatResp); err != nil {
		return "", fmt.Errorf("解析响应失败: %w", err)
	}

	if chatResp.Error != nil {
		return "", fmt.Errorf("API 错误: %s", chatResp.Error.Message)
	}

	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("API 返回空结果")
	}

	result := strings.TrimSpace(chatResp.Choices[0].Message.Content)
	if result == "" {
		return "", fmt.Errorf("API 返回空内容")
	}

	return result, nil
}

// ===== Prompt 构建 =====

// BuildFullAnalysisPrompt 构建完整的 LLM 分析 prompt，要求返回结构化 JSON
func BuildFullAnalysisPrompt(result *AnalysisResult, snap *AnalysisSnapshot, style AdvisorStyle) string {
	// 手牌描述
	handDesc := "未知"
	if len(snap.PlayerHand) >= 2 {
		handDesc = fmt.Sprintf("%s%s", cardToString(snap.PlayerHand[0]), cardToString(snap.PlayerHand[1]))
	}

	// 公共牌描述
	communityDesc := "无（翻牌前）"
	if len(snap.Community) > 0 {
		cards := make([]string, len(snap.Community))
		for i, c := range snap.Community {
			cards[i] = cardToString(c)
		}
		communityDesc = strings.Join(cards, " ")
	}

	// 位置
	position := result.Position
	if position == "" {
		position = "未知"
	}

	// 对手信息
	oppDesc := ""
	for _, opp := range snap.OpponentInfos {
		if opp.Folded {
			continue
		}
		status := ""
		if opp.AllIn {
			status = "（已全下）"
		}
		oppDesc += fmt.Sprintf("- %s: 上一动作=%s, 已下注=%d%s\n", opp.PlayerName, opp.LastAction, opp.TotalBet, status)
	}
	if oppDesc == "" {
		oppDesc = "暂无对手信息\n"
	}

	// 底池赔率信息
	potOddsDesc := "无需跟注"
	callAmount := snap.CurrentBet - snap.PlayerBet
	if result.PotOdds > 0 {
		potOddsDesc = fmt.Sprintf("%.1f:1 (需要%.0f%%胜率，跟注额=%d)", result.PotOdds, result.RequiredEquity*100, callAmount)
	}

	// 风格描述
	styleDesc := ""
	switch style {
	case StyleGTO:
		styleDesc = "GTO均衡策略：注重数学平衡，混合频率操作，不给对手可利用的漏洞"
	case StyleAggressive:
		styleDesc = "激进压迫风格：主动加注施压，利用弃牌权益，让对手在压力下犯错"
	case StyleDefensive:
		styleDesc = "稳健防守风格：保护筹码，等待强牌出击，避免边缘情况的冒险"
	case StyleExploitive:
		styleDesc = "剥削型读心风格：根据对手倾向和弱点调整策略，针对性出击"
	}

	// 可用操作
	canCheck := callAmount <= 0
	availableActions := ""
	if canCheck {
		availableActions = "过牌、加注"
	} else {
		availableActions = "弃牌、跟注、加注"
	}

	prompt := fmt.Sprintf(`你的顾问风格是「%s %s」。%s

当前局面数据：
- 阶段：%s
- 我的手牌：%s
- 公共牌：%s
- 手牌强度百分位：%.0f%%（蒙特卡洛模拟）
- 胜率：%.0f%%，平局：%.0f%%，负率：%.0f%%
- 底池赔率：%s
- 底池大小：%d
- 我的位置：%s
- 我的筹码：%d
- 大盲：%d
- 可用操作：%s

对手信息：
%s
请你作为专业德州扑克AI教练，基于以上数据进行完整分析。

**必须以纯 JSON 格式回复（不要包含任何其他文字，不要markdown代码块标记）**：
{
  "summary": "1-3句简洁自然的中文策略建议，以「%s」风格口吻，解释推荐操作及数据支撑",
  "advice": [
    {"action": "操作名(加注/跟注/过牌/弃牌)", "percentage": 建议频率0到100的数字, "reason": "原因"}
  ],
  "ranges": [
    {"playerName": "对手名", "rangeDesc": "推测的手牌范围描述", "rangeWidth": 范围宽度0到1的小数, "strength": "强牌/中等牌/弱到中等"}
  ]
}

advice 数组中各操作的 percentage 之和应为100。请给出2-3个操作建议。`,
		style.Icon(), style.String(), styleDesc,
		result.PhaseName,
		handDesc,
		communityDesc,
		result.HandStrength*100,
		result.WinRate*100, result.TieRate*100, result.LoseRate*100,
		potOddsDesc,
		snap.Pot,
		position,
		snap.PlayerChips,
		snap.BigBlind,
		availableActions,
		oppDesc,
		style.String(),
	)

	return prompt
}

// cardToString 将 Card 转为可读字符串
func cardToString(c Card) string {
	suitMap := map[Suit]string{
		Spades:   "♠",
		Hearts:   "♥",
		Diamonds: "♦",
		Clubs:    "♣",
	}
	rankMap := map[Rank]string{
		Two: "2", Three: "3", Four: "4", Five: "5",
		Six: "6", Seven: "7", Eight: "8", Nine: "9",
		Ten: "10", Jack: "J", Queen: "Q", King: "K", Ace: "A",
	}
	suit := suitMap[c.Suit]
	rank := rankMap[c.Rank]
	if suit == "" {
		suit = "?"
	}
	if rank == "" {
		rank = "?"
	}
	return rank + suit
}

// ===== 日志辅助 =====

// LogLLMResult 记录 LLM 调用结果
func LogLLMResult(playerID string, elapsed time.Duration, enhanced bool, err error) {
	if enhanced {
		log.Printf("[AI-LLM] 玩家 %s LLM 分析成功, 耗时 %dms", playerID, elapsed.Milliseconds())
	} else if err != nil {
		log.Printf("[AI-LLM] 玩家 %s LLM 调用失败, 耗时 %dms, 错误: %v", playerID, elapsed.Milliseconds(), err)
	}
}
