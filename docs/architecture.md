# 项目架构设计

## 整体架构

```
┌─────────────────┐     WebSocket      ┌─────────────────────────────┐
│   Browser (N)   │◄──────────────────►│          Go Server          │
│                 │                     │                             │
│  game.js        │     HTTP            │  cmd/server/main.go         │
│  lobby.js       │◄──────────────────►│    ├─ internal/ws/hub.go    │
│  voice.js       │     WebRTC P2P      │    ├─ internal/room/room.go│
│                 │◄────────────────►  │    └─ internal/game/        │
└─────────────────┘   (Signaling via WS)│        texas_holdem.go     │
                                        └─────────────────────────────┘
```

## 模块划分

### 后端

| 模块 | 文件 | 职责 |
|------|------|------|
| **WebSocket Hub** | `internal/ws/hub.go` | WS 连接管理、消息路由、WebRTC 信令转发、重连机制 |
| **房间管理** | `internal/room/room.go` | 房间 CRUD、玩家加入/离开/重连、游戏状态广播 |
| **游戏引擎** | `internal/game/texas_holdem.go` | 德州扑克完整规则：发牌、下注、阶段推进、摊牌评估 |
| **牌型评估** | `internal/game/evaluator.go` | 手牌评估器（高牌到皇家同花顺） |
| **扑克模型** | `internal/game/card.go` | Card、Deck 数据结构、洗牌 |
| **AI 顾问** | `internal/game/agent.go` | 蒙特卡洛胜率模拟、手牌强度、底池赔率、对手范围推断、操作建议生成 |
| **AI 机器人** | `internal/game/bot.go` | TAG/LAG/TP 三种风格的自动决策引擎 |
| **LLM 客户端** | `internal/game/llm.go` | OpenAI 兼容 API 调用、Prompt 构建、优雅降级 |
| **状态持久化** | `internal/state/state.go` | 游戏状态序列化/反序列化、debounce 保存、崩溃恢复 |

### 前端

| 模块 | 文件 | 职责 |
|------|------|------|
| **大厅** | `static/js/lobby.js` | 创建/加入房间 |
| **游戏** | `static/js/game.js` | 游戏 UI 渲染、操作交互、动画、声效 |
| **语音** | `static/js/voice.js` | WebRTC P2P 语音通话 |

## 通信协议

所有消息通过 WebSocket 传输，JSON 格式：

```json
// 客户端 → 服务器
{ "type": "join_room", "roomId": "xxx", "playerName": "Alice", "playerId": "xxx" }
{ "type": "action", "action": 2, "amount": 100 }
{ "type": "ready", "ready": true }

// 服务器 → 客户端
{ "type": "room_joined", "roomId": "xxx", "playerId": "xxx", "ownerId": "xxx" }
{ "type": "game_state", "state": { ... } }
{ "type": "error", "error": "xxx" }
```

## 并发模型

- 每个 WebSocket 连接有独立的 `readPump` 和 `writePump` goroutine
- `writePump` 从 buffered channel 读取消息，保证写入串行化
- Room 和 Game 使用 `sync.RWMutex` 保护共享状态
- 关键设计：Game 引擎内部不调用回调函数（避免锁重入死锁），由 Hub 层在调用后手动广播

## 状态同步策略

采用 **服务器权威 + 全量状态推送** 模式：
- 服务器维护完整游戏状态（手牌、筹码、下注等）
- 每次状态变化后，向每个玩家推送**个性化**的游戏状态（只能看到自己的手牌，摊牌阶段除外）
- 前端是纯展示层，不维护游戏逻辑状态

## AI 混合架构

采用**本地计算 + LLM 增强**的混合 AI 架构：

```
┌──────────────────── AI 分析流程 ────────────────────┐
│                                                       │
│  AnalyzePosition()                                    │
│  ├─ Step 1: 蒙特卡洛胜率模拟 (3000-5000次, ~50ms)   │  ← 纯本地
│  ├─ Step 2: 手牌强度百分位                            │  ← 纯本地
│  ├─ Step 3: 底池赔率计算                              │  ← 纯本地
│  ├─ Step 4: 位置分析                                  │  ← 纯本地
│  ├─ Step 5: 对手范围推断                              │  ← 纯本地
│  ├─ Step 6: 操作建议生成 (基于风格阈值)              │  ← 纯本地
│  └─ Step 7: 策略摘要生成                              │
│       ├─ [LLM 可用] → BuildPrompt → LLM API → 自然语言│  ← LLM 增强
│       └─ [LLM 不可用/超时] → generateSummary() 模板   │  ← 本地降级
│                                                       │
└───────────────────────────────────────────────────────┘
```

### LLM 配置

通过环境变量配置（12-Factor App），支持多种 LLM 供应商：

| 环境变量 | 说明 | 默认值 |
|----------|------|--------|
| `LLM_API_KEY` | API 密钥（为空则纯本地模式） | 无 |
| `LLM_BASE_URL` | API 端点 | `https://api.openai.com/v1` |
| `LLM_MODEL` | 模型名称 | `gpt-4o-mini` |

### AI 顾问风格

| 风格 | 图标 | 策略特点 |
|------|------|----------|
| GTO 均衡大师 | 🎯 | 数学平衡，混合频率操作 |
| 压迫之王 | 🔥 | 激进加注，利用弃牌权益 |
| 稳如泰山 | 🛡️ | 保护筹码，等待强牌出击 |
| 读心专家 | 🎰 | 根据对手倾向针对性出击 |

### AI 机器人风格

| 风格 | 决策引擎 | 说明 |
|------|----------|------|
| TAG 紧凶 | 纯本地规则 | 起手牌严格，入池后激进 |
| LAG 松凶 | 纯本地规则 | 宽范围入池，频繁施压 |
| TP 紧被动 | 纯本地规则 | 保守跟注为主，少主动加注 |

> 注：AI 机器人使用纯本地决策（不调用 LLM），因为机器人需要快速自动决策，LLM 延迟不可接受。
