# 开发中遇到的技术问题与解决方案

> 本文档记录了项目开发过程中遇到的所有重要技术问题、根因分析和解决方案。
> 适合面试时作为技术深度的展示素材。

---

## 问题 1：RWMutex 锁重入导致死锁（"开始游戏"无反应）

### 现象
点击"开始游戏"后页面无任何反应，后端卡死不再处理任何请求。

### 根因分析
`StartRound()` 和 `DoAction()` 内部持有 `g.mu.Lock()` 时调用了 `notify()` → `OnStateChange` 回调 → `BroadcastGameState()` → `GetGameState()` → `g.mu.RLock()`。

Go 的 `sync.RWMutex` **不支持同一 goroutine 的锁重入**，写锁内再获取读锁会永久阻塞，形成死锁。

```
goroutine:
  StartRound() → g.mu.Lock() ✅
    → notify() → OnStateChange()
      → BroadcastGameState() → GetGameState()
        → g.mu.RLock() ❌ 死锁！（写锁已被同一 goroutine 持有）
```

### 解决方案
**分离关注点**：Game 引擎只负责状态变更，不负责通知。

1. 移除 `StartRound` / `DoAction` 内部的 `notify()` 调用
2. 移除 Room 中的 `OnStateChange` 回调注册
3. 由 Hub 层（消息处理层）在调用 Game 方法后，**手动调用** `BroadcastGameState()`

### 面试要点
- Go `sync.RWMutex` 不支持重入，这是 Go 和 Java（`ReentrantReadWriteLock`）的关键区别
- 设计原则：**持有锁时不调用外部回调**，避免不可控的锁链
- 分层架构：数据层（Game）只管数据，通信层（Hub）负责广播

---

## 问题 2：两人对局时下注轮次提前结束

### 现象
两人对局，大盲注后 UTG（Under The Gun）玩家跟注后，本应轮到大盲位决定（可以加注或过牌），但系统直接推进到了下一阶段。

### 根因分析
`moveToNext()` 判断轮次结束的条件是"所有可行动玩家下注金额相同"，但缺少了一个关键条件：**每个玩家在当前阶段至少行动过一次**。

两人对局中：小盲注 5，大盲注 10。UTG（小盲）跟注到 10 后，所有人下注相同 → 系统误判为本轮结束。但大盲位还没有行动过！

### 解决方案
新增 `ActionsInPhase` 计数器：

```go
// 轮次完成条件：所有可行动玩家下注一致 且 行动次数 >= 可行动玩家数
if allBetsEqual && g.ActionsInPhase >= actionablePlayers {
    g.advancePhase()
    return
}
```

每次 `DoAction` 后 `ActionsInPhase++`，阶段推进时重置为 0。

### 面试要点
- 德州扑克规则的边界条件处理
- 简单的计数器解决了复杂的逻辑判断问题

---

## 问题 3：刷新页面导致游戏状态完全丢失（WebSocket 重连机制）

### 现象
游戏进行中刷新页面后：手牌消失、公共牌全部变成背面、筹码重置为初始值、当前行动者变化。

### 根因分析（竞态条件）
刷新页面时的时序：

```
时间线：
T1: 浏览器关闭旧 WebSocket 连接
T2: 旧连接的 readPump 收到 EOF → 执行 disconnect()
    → disconnect() 检查 connections[playerID]
    → 此时新连接还没建立，currentConn == wsc（自己还是活跃连接）
    → 执行 LeaveRoom() → RemovePlayer() → 玩家被从游戏中移除！
T3: 新页面加载完成，建立新的 WebSocket 连接
T4: 发送 join_room（带 playerId）
    → HasPlayer() 返回 false（玩家已在 T2 被移除）
    → 走新建玩家路径 → 全新的初始状态
```

**核心问题**：旧连接断开和新连接建立之间存在时间差（约几百毫秒到数秒），这个窗口期内玩家会被移除。

### 解决方案：三层防护的重连机制

#### 第一层：前端 - playerId 持久化 + 重连识别
```javascript
// join_room 时带上已有的 playerId
const existingPlayerId = sessionStorage.getItem('dp_playerId');
send({
    type: 'join_room',
    playerName: playerName,
    roomId: roomId,
    playerId: existingPlayerId || '',
});
```
使用 `sessionStorage` 保存 `playerId`，刷新页面后能带上同一个 ID。

#### 第二层：前端 - beforeunload 标记防止自动重连干扰
```javascript
let isPageUnloading = false;
window.addEventListener('beforeunload', () => { isPageUnloading = true; });

ws.onclose = () => {
    if (isPageUnloading) return; // 页面刷新/关闭，不自动重连
    setTimeout(connectWS, 3000); // 意外断开才重连
};
```
防止旧页面的 `onclose` 回调在页面卸载时还尝试自动重连。

#### 第三层：后端 - 延迟断开 + 连接替换

**handleJoinRoom 支持重连**：
```go
if playerID != "" && r.Game.HasPlayer(playerID) {
    // 重连：替换连接，不新建玩家
    oldConn.client = nil // 防止旧连接断开时执行 LeaveRoom
    r.ReconnectClient(client) // 只替换 Client 的 SendFunc
    return
}
```

**disconnect 延迟移除**：
```go
if r.Game.IsRoundActive() {
    // 游戏进行中，不立即移除，给 5 秒重连窗口
    go wsc.delayedDisconnect(r, clientID)
} else {
    wsc.performLeave(r, clientID)
}
```

`delayedDisconnect` 等待 5 秒后再检查：如果 `connections[playerID]` 已被新连接替换，说明重连成功，取消移除。

#### 完整时序（修复后）：

```
T1: 浏览器开始刷新，触发 beforeunload → isPageUnloading = true
T2: 旧 WS 连接关闭 → onclose 不自动重连
T3: 旧连接 readPump 收到 EOF → disconnect()
    → 游戏进行中 → delayedDisconnect() 异步等待 5 秒
T4: 新页面加载，建立新 WS 连接
T5: 新连接发送 join_room（带 playerId）
    → HasPlayer() 返回 true → 走重连路径
    → oldConn.client = nil（标记旧连接不要清理）
    → connections[playerID] = newConn（替换活跃连接映射）
    → ReconnectClient() 替换 Room 中的 Client 连接
    → BroadcastGameState() → 恢复完整游戏状态
T6: delayedDisconnect 5 秒后检查
    → connections[playerID] != wsc → 已重连 → 取消移除
```

### 面试要点
- **竞态条件识别**：刷新页面 = 断开旧连接 + 建立新连接，两个异步操作之间存在时间窗口
- **多层防护设计**：前端标记 + 后端延迟移除 + 连接替换，三层确保万无一失
- **WebSocket 连接生命周期管理**：readPump/writePump 的 goroutine 管理
- **并发安全**：`sync.RWMutex` 保护 connections map，避免数据竞争

---

## 问题 4：操作区 display:none 导致牌桌抖动

### 现象
点击跟注等操作后，牌桌会突然抖一下（位置和大小发生跳变）。

### 根因分析
操作区使用 `display: none` 隐藏，这会导致该元素**完全从文档流中移除**，触发 flex 布局重新计算。牌桌的容器尺寸因此发生变化，产生视觉跳动。

### 解决方案
操作区始终保持 `display: flex`，不同状态显示不同内容：
- 等待阶段：显示"等待所有玩家准备..."
- 摊牌阶段：显示"摊牌结算中..."
- 已弃牌/已全下：显示对应状态提示
- 轮到自己：显示可点击的操作按钮
- 非自己回合：显示置灰按钮 + "等待 XX 操作中..."

### 面试要点
- CSS 布局稳定性：`display:none` vs `visibility:hidden` vs 固定占位
- **永远不要用 display:none 隐藏影响布局的关键元素**

---

## 问题 5：座位视角固定导致体验差

### 现象
不同玩家看到的牌桌布局完全一样（按服务器返回的顺序排列），自己可能在上方、左方等不直觉的位置。

### 解决方案
实现**视角旋转**：以自己为基准重新计算每个玩家的视觉位置。

```javascript
const myIndex = players.findIndex(p => p.id === myPlayerId);
const visualPos = (idx - myIndex + totalPlayers) % totalPlayers;
// visualPos=0 永远是正下方（自己的位置）
```

### 面试要点
- 标准扑克游戏的**第一人称视角**实现
- 简单的模运算解决环形座位旋转问题

---

## 问题 6：声效刺耳

### 现象
Web Audio API 合成的音效过于尖锐刺耳，影响用户体验。

### 解决方案
- 所有音效添加 `BiquadFilter`（低通滤波器）消除高频
- 噪声类音效改用带通滤波（`bandpass`）替代高通，更自然
- 筹码声从 `square` 方波改为 `triangle` 三角波
- 整体频率降低 40-60%，音量降低 30-50%

### 面试要点
- Web Audio API 的 `AudioContext` → `OscillatorNode` → `BiquadFilterNode` → `GainNode` 音频处理链
- 零文件依赖的音效系统：所有音效纯代码合成，不需要部署音频资源

---

## 问题 7：牌桌提示层与座位层重叠，导致信息遮挡和布局混乱

### 现象
在 2 人或少人数牌局中，等待提示、摊牌提示、底部操作区和玩家座位会相互压住：
- "等待所有玩家准备" 会挡住底部玩家区域
- "摊牌结算中" 与结算信息条和操作栏叠在一起
- 非房主视角下尤其容易感觉牌桌层次混乱

### 根因分析
问题本质不是单个元素定位错误，而是**多个视觉层没有被拆开**：

1. 座位层、牌桌提示层、结算信息层、控制栏都依赖绝对定位或负边距
2. 少人数场景仍沿用固定座位分布，导致 2 人局上下空间没有被合理利用
3. 状态提示直接挂在牌桌内部，和公共牌、手牌、头像共享同一视觉层
4. 操作区和准备区没有形成主次关系，用户视线会在牌桌边缘来回跳

### 解决方案
这次改动将牌桌页面拆成 4 层：**背景层 → 牌桌层 → 状态通知层 → 控制停靠层**。

关键点：

```javascript
const seatLayoutPresets = {
  2: [
    { left: '50%', top: '84%', transform: 'translate(-50%, -50%)', layout: 'bottom' },
    { left: '50%', top: '18%', transform: 'translate(-50%, -50%)', layout: 'top' },
  ],
  // ... 其他人数布局
};
```

- 通过 `seatLayoutPresets` 按玩家人数分配座位位置，少人数不再套用多人局外圈布局
- 新增 `table-notice-layer`，把等待态/摊牌态提示从牌桌内部挪到独立通知层
- 新增 `control-dock`，让操作区和准备区固定停靠在牌桌下方，不再用重叠方式"贴"在牌桌边缘
- 优化背景为更克制的暗色渐变 + 环境光，不再让外发光抢走主体注意力

### 面试要点
- 这是一个典型的**信息层级设计问题**，不能只靠调 `z-index` 修复
- 解决重叠问题时，优先拆分视觉层，而不是继续堆更多绝对定位
- 针对不同玩家人数做自适应座位布局，比"一套坐标打天下"更符合实时游戏 UI 场景
- 游戏 UI 优化不只是"更好看"，核心是降低视线跳跃和误操作成本

---

## 问题 8：牌桌座位与公共牌、操作区发生重叠（少人数与特定座位布局问题）

### 现象
1. 左右两侧玩家（如 3 人局的玩家 2 和玩家 3）的手牌会向牌桌中心延伸，与中央的公共牌发生严重重叠。
2. 底部玩家（玩家 1）的头像和信息，会和下方的 `action-area`（操作面板）发生垂直方向的相互遮挡。

### 根因分析
1. **Flex 布局方向未正确隔离**：此前在 `game.js` 中动态通过 `seat.dataset.layout = ...` 设置布局方向（top/bottom/left/right），但 `style.css` 中仍残留旧的按位置索引（`data-pos`）设定 `flex-direction` 的代码。导致左侧和右侧座位的 `flex-direction` 均为 `row`（卡牌在左，头像在右）。这使得左侧座位卡牌向内侧（牌桌中心）延伸并直接侵入公共牌区域。
2. **绝对定位的坐标拥挤**：`game.js` 中的座位坐标预设（`seatLayoutPresets`）过于向牌桌中心聚拢（例如 `left: 24%` 和 `left: 76%`），在小屏幕或特定比例下，会直接与公共牌的固有宽度（约 400px）发生碰撞。
3. **底部空间不足**：底部的座位坐标设为 `top: 84%`，由于牌桌容器（`.poker-table`）没有预留足够的底部外边距（`margin-bottom`），导致底部座位在绝对定位下直接溢出牌桌容器，并被下方层级更高（`z-index: 100`）的 `.action-area` 遮盖。

### 解决方案
1. **重构座位的 Flex 排版控制**：在 `style.css` 中彻底移除 `data-pos` 相关的样式，统一使用 `data-layout` 属性控制流向。
   - `left` 对应 `row-reverse`（头像在左，卡牌在右，防止向中心过度延伸）。
   - `right` 对应 `row`（卡牌在左，头像在右）。
   - `top` 对应 `column-reverse`，`bottom` 对应 `column`。
2. **优化座位坐标字典（`seatLayoutPresets`）**：将预设坐标统一抽取为常量字典 `P`，并将左右两侧的座位坐标向外圈扩散（例如从 `24%` 外扩至 `18%` 或 `10%`），同时将底部座位略微上移至 `top: 82%`。
3. **增加底部安全距离**：为 `.poker-table` 增加 `margin-bottom: 24px`，确保底部溢出的座位元素不会和下方的控制面板发生碰撞。

### 面试要点
- **CSS Flexbox 与 DOM 顺序的结合**：理解 `row-reverse` 在固定 DOM 结构（代码总是先渲染卡牌，再渲染头像）下如何改变视觉呈现，从而实现"两侧卡牌均朝向牌桌内侧但又不侵占中心"的对称美感。
- **响应式游戏桌面的绝对定位策略**：在椭圆牌桌上，座位的百分比坐标设计需要考虑到极值（边界碰撞），特别是固定尺寸的公共牌区域如何压缩两侧可用空间。
- **UI 遮挡排查思路**：重叠往往是由于 z-index 叠加关系与容器没有为绝对定位的子元素预留安全边界（Margin/Padding）导致，通过分层盒模型思维能快速解决。

---

## 问题 9：玩家手牌遮挡牌桌中央的底池（Pot）显示

### 现象
底部玩家（也就是视角中心玩家）手牌被放大或本身尺寸较大时，会向上延伸，盖住牌桌中央下方的"底池（Pot）"文字和金额显示。

### 根因分析
`.poker-table` 内使用了 `flex-direction: column` 加上 `justify-content: center` 进行垂直居中排布。
DOM 结构顺序为先渲染 `.community-cards`（公共牌），后渲染 `.pot-display`（底池）。
这导致底池永远位于公共牌的下方。而底部玩家座位的绝对定位通常在牌桌底部（例如 `top: 84%`），当手牌较多或尺寸较大时会向上占据几十像素的空间，正好与位于牌桌中央偏下的底池元素发生空间冲突（Overlap）。

### 解决方案
利用 Flexbox 的 `order` 属性进行视觉重排，将底池从公共牌下方移至公共牌上方。
1. **调整显示层级（Order）**：给 `.pot-display` 加上 `order: -1`，令其视觉上跳到公共牌上方，避开下方拥挤的手牌区域。
2. **释放垂直空间**：去掉 `.community-cards` 的 `margin-bottom`，改为 `margin-top`。同时对底池的内边距做瘦身处理（`padding: 10px 32px; gap: 2px`），并将字体适当缩小（`font-size: 28px`）。
3. **视觉重心上移**：给 `.poker-table` 添加 `padding-bottom: 20px`，将内部处于 flex flow 中的核心元素（公共牌和底池）整体向上推移，彻底避免与底部玩家手牌发生任何触碰。

### 面试要点
- **HTML 语义与视觉顺序分离**：通过 Flexbox 的 `order` 属性，我们可以在不修改 HTML DOM 树顺序（保持结构语义连贯：先发牌再看池）的前提下，自由调配视觉上的呈现位置。
- **空间冲突的降维打击**：当下方空间被"玩家手牌"这个硬边界锁死时，不要强行调整座位的绝对定位，而是运用 Flexbox 整体上移重心，这种解法鲁棒性更强，不受设备屏幕比例影响。

---

## 问题 10：玩家手牌与公共牌发生交叠，且牌桌边缘空间利用率低

### 现象
在屏幕较小或牌桌高度受限时，底部玩家的手牌会与中心区域的公共牌发生交叠。此外，原先椭圆形的牌桌导致四周角落空间被浪费，玩家座位不得不向中心挤压。

### 根因分析
原牌桌采用 `border-radius: 50%` 实现了纯椭圆形状，椭圆在垂直方向的上下边缘非常靠近中心点，导致位于 `top: 85%` 等内侧坐标的底部玩家与位于牌桌中央的公共牌垂直距离过短。当屏幕高度受限时，极易产生碰撞与交叠（Overlap）。

### 解决方案
1. **重塑牌桌形状**：将 `border-radius: 50%` 修改为固定像素的圆角（如 `160px`），将牌桌形状从椭圆改为现代风格的"圆角矩形"。这不仅增加了上下边缘到中心的物理距离，也释放了四个角落的空间。
2. **座标外扩扩散**：修改 `game.js` 中的座位分布字典 `P`，将所有边缘玩家的位置进一步向外围扩展（例如底部玩家从 `top: 85%` 移动到 `top: 92%`，左右侧玩家的 `left` 从 `10%` 外扩到 `6%`），充分利用圆角矩形释放出来的空间。
3. **增加垂直展示高度**：在 CSS 视口响应中，将牌桌高度从 `min(54vh, 560px)` 适度放宽到 `min(60vh, 600px)`，在不影响底部操作栏的前提下，为牌桌提供更充裕的垂直展示空间。

### 面试要点
- **形状与可用面积的 Trade-off**：纯椭圆 UI 在矩形网页容器中对空间的浪费极大，改用大圆角的矩形（Stadium Shape 或 Rounded Rectangle）能在维持"德州扑克桌"心智模型的同时，最大化游戏有效互动面积。
- **响应式中的固定像素圆角技巧**：利用固定的 `border-radius`（如 160px）结合流式的 `vw/vh` 宽高比，可以实现无论屏幕怎么拉伸，四个角的曲率都能保持完美的物理圆弧过渡；而不会像使用 `50%` 那样随着宽高比变化被拉伸成怪异的变形椭圆。

---

## 问题 11：牌桌与操作区视觉占比偏小，沉浸感不足

### 现象
在桌面端大屏幕下，牌桌和底部操作栏显得较为局促，留白过多，不够大气。UI 提示文案"固定第一人称视角..."也显得多余且干扰视觉。

### 根因分析
原设计的尺寸（`width: 88vw`, `height: 60vh`）在视觉上较为保守。操作按钮尺寸偏向常规 Web 组件，缺乏游戏界面的"打击感"和分量感。

### 解决方案
1. **视觉减负**：移除干扰视觉的静态提示文案，让用户聚焦于牌桌本身。
2. **增大核心区域**：将牌桌基准尺寸从 `88vw/60vh` 提升至 `92vw/65vh`，使其在视觉上更具张力。
3. **操作区同步放大**：同比例放大操作区按钮（padding 增加、font-size 增大）、输入框及容器内边距。例如 `action-btn` 的 padding 从 `14px 32px` 增加到 `16px 40px`，使其更符合游戏界面的大尺寸交互习惯。

### 面试要点
- **游戏 UI 的"分量感" (Visual Weight)**：与常规 CRUD 网页不同，游戏界面需要更夸张的尺寸和更强的视觉反馈来提升沉浸感。
- **Fitts's Law 在游戏操作中的应用**：增大高频操作按钮（如"跟注"、"加注"）的尺寸，显著降低了用户的瞄准难度和操作时间，减少误触风险。

---

## 问题 12：CSS 语法错误导致扑克牌面显示异常（角标消失、小牌空白）

### 现象
1. 大部分牌只显示中间大花色符号，左上角和右下角的数字/花色角标消失（仅10、Q等多字符牌偶现）
2. 对手的小牌完全空白，没有任何数字和花色信息
3. 玩家手牌的方块牌角标数字缺失

### 根因分析
**两个独立问题叠加造成：**

#### 1. CSS box-shadow 属性语法断裂（关键错误）
`.poker-card` 的 `box-shadow` 声明中，最后一个值后面有一个**多余的逗号**，紧接着换行到 `position: relative;`：

```css
/* 错误代码 */
box-shadow:
    0 4px 16px rgba(0, 0, 0, 0.3),
    0 2px 4px rgba(0, 0, 0, 0.2),
    inset 0 2px 0 rgba(255, 255, 255, 0.9),   /* ← 尾部逗号 */
    position: relative;                          /* ← 被当作 box-shadow 值解析 */
}
    inset 0 -2px 4px rgba(0, 0, 0, 0.05);      /* ← 孤立在声明块外 */
    transition: var(--transition);               /* ← 全部失效 */
    position: relative;
    ...
```

CSS 解析器将 `position: relative` 误作 `box-shadow` 的一个值，导致整个 `box-shadow` 声明无效。更严重的是，右花括号 `}` 提前关闭了 `.poker-card` 规则块，后面的 `transition`、`border`、`transform-style`、`overflow` 等属性全部变成孤立的无效 CSS 文本，**牌面的基础定位和溢出裁切全部失效**。

#### 2. 小牌角标被 `display: none` 隐藏
```css
.poker-card.small .card-corner,
.poker-card.small .card-corner-br {
    display: none;
}
```
之前的修改移除了 `card-center`（中间大花色）但只保留了角标，却忘了更新小牌的样式——小牌角标仍被隐藏，导致对手的小牌彻底变成白板。

### 解决方案
1. **修复 box-shadow 语法**：去掉多余逗号，将所有属性正确放入同一声明块：
```css
.poker-card {
    box-shadow:
        0 4px 16px rgba(0, 0, 0, 0.3),
        0 2px 4px rgba(0, 0, 0, 0.2),
        inset 0 2px 0 rgba(255, 255, 255, 0.9),
        inset 0 -2px 4px rgba(0, 0, 0, 0.05);  /* 正确闭合 */
    transition: var(--transition);
    position: relative;
    overflow: hidden;
    /* ... */
}
```

2. **恢复小牌角标 + 添加中间花色**：
   - 移除 `.poker-card.small .card-corner { display: none }` 规则
   - 小牌角标改为缩小字号（14px）+ 调整定位
   - JS 中的 `createCardElement` 重新加回 `card-center`（中间大花色符号）

3. **添加内边框装饰**：通过 `::before` 伪元素为正面牌添加内边框，增加精致感

### 面试要点
- **CSS 声明块的解析行为**：浏览器遇到无效属性值时会跳过整个声明，但如果花括号被错误关闭，后续所有属性都会失效。这种错误在 CSS 中**不会报错**，只能通过 DevTools 中"属性被划掉"来发现
- **多错误叠加的排查策略**：截图中牌面异常是两个独立 bug 同时作用的结果（CSS 语法断裂 + 小牌角标隐藏），需要逐一排查而非只修一个就停
- **CSS 工程化的重要性**：使用 PostCSS / Stylelint 等工具可以在开发阶段就捕获这类语法错误，避免进入生产环境

---

## 问题 13：摊牌阶段刷新页面导致"下一局"按钮消失 + 结算框与按钮交叠

### 现象
1. 摊牌后正常显示结算结果和"下一局"按钮，但刷新页面后"下一局"按钮消失，只剩结算信息条
2. 结算信息条（底部金色条）和"下一局"按钮分属不同区域，在小屏幕或特定布局下会与牌桌座位交叠

### 根因分析

#### 问题 1：刷新后玩家被移除（断线保护范围不够）

`disconnect()` 中判断是否等待重连的条件是 `IsRoundActive()`：

```go
func (g *TexasHoldem) IsRoundActive() bool {
    return g.RoundStarted && g.Phase != PhaseWaiting && g.Phase != PhaseShowdown
}
```

**摊牌阶段时**：`RoundStarted = false`，`Phase = PhaseShowdown`，所以 `IsRoundActive()` 返回 `false`。

这意味着摊牌阶段刷新页面时，后端认为"游戏未进行"，**立即执行 `performLeave()` 移除玩家**，而不是等待 5 秒重连窗口。虽然前端很快重连（通常几百毫秒），但存在竞态：

```
T1: 旧 WS 断开 → disconnect() → IsRoundActive() = false → performLeave() 立即移除玩家
T2: 新页面 WS 连接 → join_room(playerId) → HasPlayer() = false（已被移除）→ 走新建玩家路径
```

新建的玩家没有游戏状态、不是房主，所以看不到"下一局"按钮。

#### 问题 2：结算框和下一局按钮分层渲染

结算信息条在 `table-notice-layer` 的 `showdownInfoHost` 中渲染，"下一局"按钮在 `control-dock` 的 `bottomBar` 中渲染。两者纵向堆叠，占用过多垂直空间，容易与牌桌交叠。

### 解决方案

#### 1. 扩大断线保护范围：新增 `IsInProgress()` 方法

```go
// IsInProgress 判断当前游戏是否在"不应移除玩家"的状态
func (g *TexasHoldem) IsInProgress() bool {
    g.mu.RLock()
    defer g.mu.RUnlock()
    if g.RoundStarted && g.Phase != PhaseWaiting {
        return true
    }
    // 摊牌阶段也不应移除玩家
    if g.Phase == PhaseShowdown {
        return true
    }
    return false
}
```

在 `disconnect()` 中使用 `IsInProgress()` 替代 `IsRoundActive()`：

```go
if r.Game.IsInProgress() {
    go wsc.delayedDisconnect(r, clientID) // 等待 5 秒重连
} else {
    wsc.performLeave(r, clientID) // 立即移除
}
```

#### 2. 结算框与下一局按钮合并到同一行

将"下一局"按钮从 `bottomBar` 移入 `showdownInfoHost` 的结算信息条中，使用 `display: flex` 让结算文字、牌力标签、下一局按钮水平排列在同一行：

```css
.showdown-info-bar {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-wrap: wrap;
    gap: 14px;
}
```

### 面试要点
- **状态机的"保护边界"设计**：游戏有多个阶段（等待→翻牌前→翻牌→转牌→河牌→摊牌），断线保护不仅要覆盖"正在进行的回合"，还要覆盖"等待用户交互的中间态"（摊牌结算后等待房主点下一局）
- **竞态条件的时序分析**：刷新页面的断开-重连时间窗口只有几百毫秒，但足以导致玩家被错误移除。通过延迟断开 + 连接替换来消除竞态
- **UI 信息密度优化**：将相关功能（结算结果 + 操作按钮）合并到同一个视觉容器，减少页面纵向占用，避免与固定定位的游戏元素交叠

---

## 问题 14：CSS 响应式布局在极端比例屏幕下的交叠与形变（前端架构重构）

### 现象
在超宽屏显示器、或者带书签栏/多标签页的矮屏笔记本上，原有的 CSS 视口单位（如 `dvh`, `vw`, `vh`, `cqw`, `cqh`）导致：
1. 牌桌高度被严重挤压变形。
2. 绝对定位的玩家座位、头像与底部的控制面板（操作按钮、进度条等）发生严重的互相重叠（Overlap）。
3. 容器查询和视口单位计算差异导致布局极其脆弱，修改任何一个元素的尺寸都会引发连锁崩塌。

### 根因分析
原先的布局方案过度依赖纯 CSS 的流式响应机制（Fluid Responsive），期望通过 `min()` 和视口百分比来自动兼容所有屏幕：
1. **坐标系混乱**：扑克牌、座位坐标、公共牌混用了百分比、视口宽高比和相对定位，导致它们在极端宽高的屏幕中计算出的物理像素位置发生相互穿透。
2. **缺乏空间隔离**：底部操作区高度是不确定的，当窗口高度极度缩小（矮屏）时，底部操作栏向上挤压，直接覆盖到通过绝对定位放置在 `bottom: 10%` 的座位上。
3. **响应式方案的局限**：CSS 很难表达“请把这个区域当作一个 16:9 的整体画板，在任何情况下保持比例等比缩放”的强烈约束。

### 解决方案
彻底推翻纯 CSS 视口自适应方案，引入**“固定逻辑分辨率 + JS 动态等比缩放（Scale） + 三段式绝缘 Flex”**的降维打击方案：

1. **三段式绝缘结构（Flex Layout）**：
   将页面严格划分为：`TopBar`（固定高度、`flex-shrink:0`） + `TableArea`（`flex:1`，霸占剩余空间、`overflow:hidden`） + `ControlDock`（固定高度或内容撑开，永不挤压）。从物理 DOM 树的层面上杜绝了控制栏与牌桌的重叠可能。
2. **固定物理画板（Canvas-like）**：
   在 `TableArea` 内部，创建一个固定逻辑分辨率的容器（如 `width: 1200px; height: 600px;`）。将所有的扑克牌尺寸、座位坐标（如 `left: 600px; top: 560px`）、底池等统一改回绝对固定的像素（`px`）定位，彻底抛弃 `vw/vh`。
3. **JS ResizeObserver 引擎**：
   通过 JS 监听 `TableArea`（剩余可用空间）的尺寸变化，动态计算最小缩放比例，并通过 `transform: translate(-50%, -50%) scale(r)` 整体缩放 1200x600 的画布。

## 问题 15：游戏房间座位布局与动画深度优化

### 现象
1. 主视角（底部）玩家的手牌显示在头像左侧，用户期望在右侧。
2. 摊牌结算信息（Showdown Info Bar）与公共牌区域和底部玩家信息产生重叠遮挡。
3. 游戏缺乏各环节的动画表现：发牌无动效、翻牌无过渡、操作反馈（弃牌/All-In/下注）没有视觉提示。

### 根因分析
1. `.seat[data-layout="bottom"]` 使用 `flex-direction: row;` 导致内部排列为「牌(左) + 头像信息(右)」，而用户期望的是「头像信息(左) + 牌(右)」。
2. `.table-notice-layer` 绝对定位 `top: 280px` 正好位于公共牌下方和底部玩家上方的中间带，当结算条信息量大时会与两端的内容区重叠。
3. 原系统仅在 `justStarted` 和 `justShowdown` 两个时点给主视角卡片添加了简单的 CSS 动画类，缺乏以下维度的动画覆盖：
   - 其他玩家的发牌（牌背飞入）动画
   - 公共牌 placeholder 透明度提示
   - 玩家操作反馈：弃牌（淡出灰度化）、All-In（脉冲高光）、下注（筹码弹跳）
   - 赢家（金色光晕呼吸灯）
   - Toast 通知（滑入淡出）
   - 当前行动玩家（呼吸灯边框）

### 解决方案
1. **Flex 反向布局**：将 `.seat[data-layout="bottom"]` 改为 `flex-direction: row-reverse; align-items: center; gap: 12px;`，并相应调整底部座位的 `left` 偏移到 `640px` 使整体视觉居中。
2. **结算层重定位**：将 `.table-notice-layer` 下移到 `top: 340px`，宽度扩展到 `700px`；同时缩小 `.showdown-info-bar` 的内边距和字体，增加 `flex-wrap` 防止内容溢出。
3. **完整的动画系统**（10+ 个 `@keyframes`）：
   ```css
   /* 核心动画列表 */
   cardDeal      — 主视角发牌（缩放+位移+模糊→清晰）
   cardDealOther — 其他玩家发牌（牌背旋转飞入）
   cardFlip      — 公共牌 3D 翻转（rotateY + brightness 闪光）
   cardShowdown  — 摊牌翻牌（rotateY + scale 弹跳 + brightness）
   chipBounce    — 下注筹码弹跳
   foldFade      — 弃牌淡出灰度化
   allinPulse    — All-In 红色脉冲
   winnerGlow    — 赢家金色光晕
   showdownBarEnter — 结算条入场
   toastSlideIn  — Toast 滑入
   activeBreath  — 当前行动玩家呼吸灯
   ```
4. **JS 状态差异驱动动画**：在 `renderSeats()` 中通过对比 `prevGameState` 和当前 `gameState` 的每个玩家状态差异（`folded`、`allIn`、`bet`），精准触发相应的 CSS 动画类。

### 面试要点
- **声明式动画架构**：通过 CSS `@keyframes` + JS 状态差异检测（`prevState vs currentState`）实现声明式动画驱动，避免命令式 `setTimeout` 链条的维护噩梦。
- **3D CSS Transform 在游戏 UI 中的应用**：`rotateY` + `perspective` + `preserve-3d` 构建真实卡牌翻转效果。
- **`cubic-bezier(0.34, 1.56, 0.64, 1)` 弹跳曲线**：超过 1.0 的控制点使动画产生「过冲+回弹」的物理弹性手感。
- **微交互设计原则**：每个用户操作（弃牌/下注/All-In）都应有即时视觉反馈，减少认知延迟。

---

## 问题 16：摊牌后点击"下一局"报"还有玩家未准备"（CanStart 逻辑缺陷）

### 现象
6 人局中部分玩家 ALL IN 输光（筹码归零）后，房主点击"下一局"按钮，提示"还有玩家未准备"，无法继续游戏。但按业务逻辑，下一局不应需要手动准备。

### 根因分析
`StartNewRound()` 流程：
1. 调用 `AutoReadyAll()` — 将筹码 > 0 的玩家设为 `IsReady = true`，筹码 = 0 的设为 `false`
2. 调用 `CanStart()` — 遍历 **所有玩家**（包括筹码为 0 的），只要有一个 `!p.IsReady` 就返回 `false`

问题在于 `CanStart()` 没有排除筹码为 0 的玩家。`AutoReadyAll()` 正确地把他们标记为 `false`（因为没筹码不能参与），但 `CanStart()` 把他们当作"未准备"处理，导致逻辑矛盾。

### 解决方案
修改 `CanStart()` 跳过筹码为 0 的玩家，只检查有筹码的玩家是否准备好，并确保至少有 2 人：

```go
func (g *TexasHoldem) CanStart() bool {
    g.mu.RLock()
    defer g.mu.RUnlock()
    if len(g.Players) < 2 {
        return false
    }
    readyCount := 0
    for _, p := range g.Players {
        if p.Chips <= 0 {
            continue // 跳过筹码为0的玩家
        }
        if !p.IsReady {
            return false
        }
        readyCount++
    }
    return readyCount >= 2
}
```

### 面试要点
- **业务逻辑一致性**：`AutoReadyAll()` 和 `CanStart()` 对"有效玩家"的定义必须一致，否则会产生状态矛盾。这是一类常见的 bug 模式——两个函数各自正确，但组合使用时因隐含假设不同而产生 bug。
- **防御性编程**：游戏状态机中，每个阶段转换的前置条件检查需要覆盖所有边界情况（如玩家筹码归零、掉线等）。
- **可以延伸讨论**：状态机设计模式、游戏后端中的"观察者"vs"参与者"角色分离。

---

## 问题 17：筹码为 0 的玩家未参与游戏但被算为"活跃"，导致最后一人时不自动结算

### 现象
6 人局中 C 玩家筹码为 0 未参与本局，其他所有玩家弃牌后只剩 F 一人，游戏却没有自动结算，一直卡在"等待 FFF 操作中"。

### 根因分析
`StartRound()` 中重置玩家状态时，所有玩家的 `Folded` 都被设为 `false`（包括筹码为 0 的玩家）：
```go
for _, p := range g.Players {
    p.Folded = false  // 所有人都被标记为"未弃牌"
}
```
虽然筹码为 0 的玩家不会被发牌（`if p.Chips > 0` 才发牌），但 `countActivePlayers()` 只检查 `!p.Folded`：
```go
func (g *TexasHoldem) countActivePlayers() int {
    for _, p := range g.Players {
        if !p.Folded { count++ }  // 筹码为0的玩家也被计入
    }
}
```
所以当其他人都弃牌后，`countActivePlayers()` 返回 2（F + C），不满足 `<= 1` 的条件，不触发 `resolveWinner()`。

### 解决方案
在 `StartRound()` 重置玩家状态时，筹码为 0 的玩家直接标记为 `Folded = true`：

```go
for _, p := range g.Players {
    p.Hand = nil
    p.Bet = 0
    p.TotalBet = 0
    p.AllIn = false
    p.IsDealer = false
    if p.Chips <= 0 {
        p.Folded = true   // 筹码为0，不参与本局
    } else {
        p.Folded = false
    }
}
```

### 面试要点
- **"幽灵玩家"问题**：筹码为 0 的玩家在游戏逻辑中处于一个模糊状态——在房间内但未参与牌局。这种"边界身份"如果没有在状态重置时正确处理，就会在后续逻辑判断中产生幽灵效应。
- **单一数据源原则**：`countActivePlayers()` 依赖 `Folded` 字段判断活跃性，那么 `StartRound()` 就必须保证 `Folded` 的语义正确覆盖所有"不参与"的情况。这是"数据一致性"在游戏状态管理中的体现。
- **可以延伸讨论**：游戏中"观众/旁观者"角色的设计模式，以及如何用状态枚举（`Active`/`Folded`/`Sitting Out`/`Busted`）替代布尔字段来更精确地表达玩家状态。

---

## 问题 18：All-In 边池（Side Pot）结算缺失——赢家错误地获得全部底池

### 现象
当筹码少的玩家 A（100 筹码）All-In，筹码多的玩家 B（1000 筹码）跟注，A 赢了后获得整个 1100 的底池。按德州扑克规则，A 最多只能赢 200（每人 100），B 多投入的 900 应退回。多人 All-In 的场景更复杂，完全没有边池机制。

### 根因分析
原 `resolveWinner()` 实现极度简化：直接将整个 `g.Pot` 全部分给牌力最好的玩家。没有根据各玩家的 `TotalBet` 建立边池，违反了德州扑克的核心结算规则：**玩家只能赢取每位对手与自己投入相同金额的部分**。

### 解决方案

#### 1. 边池构建算法 (`buildSidePots`)
按玩家的 `TotalBet` 从小到大分层：

```
例：A 投入 100，B 投入 500，C 投入 1000
层级 1 (0→100):  每人贡献 100，共 300 → 主池（A、B、C 竞争）
层级 2 (100→500):  B 贡献 400，C 贡献 400，共 800 → 边池 1（B、C 竞争）
层级 3 (500→1000):  C 贡献 500，共 500 → 边池 2（仅 C，退回）
```

算法步骤：
1. 收集所有下注玩家（包括已弃牌的，因为他们的钱也在池中）
2. 按 `TotalBet` 排序得到不同层级
3. 逐层计算：该层每人能贡献多少 × 参与人数 = 该池金额
4. 只有未弃牌且投入≥该层级的玩家有资格竞争

#### 2. 逐池结算 (`resolveWinner`)
```go
for _, pot := range sidePots {
    // 找出本池有资格的未弃牌玩家
    // 比较牌力，找到本池赢家
    // 分配本池奖金（平局则平分）
}
```

#### 3. 前端展示
- 摊牌阶段如果有多个边池，底池区显示各池金额
- 结算条显示边池分配标签

### 面试要点
- **边池算法**：这是德州扑克引擎最核心的算法之一。按 TotalBet 分层的思路类似于"水位线"算法——每个层级就是一条水位线，水位线以下的所有玩家都要贡献筹码到该池。
- **弃牌玩家的贡献不能遗忘**：弃牌玩家虽然没有资格竞争边池，但他们之前投入的筹码仍然在池中。这要求 `buildSidePots` 遍历所有下注玩家，而不只是未弃牌的。
- **数据一致性**：`TotalBet` 字段的准确性是整个边池系统的基础，需要在 `placeBet` 中同步维护。
- **可以延伸讨论**：更复杂的多人 All-In 场景（如 4 人不同筹码量 All-In）、大型扑克平台的结算引擎设计、以及如何用单元测试覆盖边池的边界情况。

---

## 问题 19：边池信息仅在摊牌阶段以文字形式展示，缺乏可视化和实时性

### 现象
当有多人 All-In 产生边池时，玩家在游戏进行中完全看不到边池的分配情况，只有在摊牌阶段的信息条中以小标签的形式展示"主池: 300 边池1: 800"，不够直观，也无法帮助玩家在游戏中做决策。

### 根因分析
1. **后端只在结算时构建边池**：`buildSidePots()` 仅在 `resolveWinner()` 中被调用，游戏进行中 `sidePots` 字段始终为 `nil`。
2. **前端展示形式单一**：边池信息只在摊牌信息条中以文字标签形式出现，与底池数字混在一起，信息密度低。
3. **缺乏层级关系展示**：看不出每个池有哪些玩家有资格竞争、每个池的赢家是谁。

### 解决方案

#### 1. 后端实时计算边池预览
在 `GetGameState()` 中，当游戏进行中有 All-In 玩家时，实时调用 `buildSidePots()` 生成边池预览：

```go
currentSidePots := g.SidePots
if g.RoundStarted && g.Phase != PhaseShowdown && currentSidePots == nil {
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
```

注意：这里不修改 `g.SidePots` 本身（用局部变量），避免影响实际结算逻辑。

#### 2. 前端边池可视化组件
在牌桌中央底池下方添加可视化边池展示区域：
- 每个边池用不同颜色的"筹码标签"展示（金色主池、紫色边池1、绿色边池2…）
- 每个标签显示：池名称 + 金额 + 参与人数
- Hover 可查看参与者名单
- 摊牌阶段高亮标记每个池的赢家（👑 图标）
- 入场使用弹跳动画（`cubic-bezier(0.34, 1.56, 0.64, 1)` 弹性缓动）

#### 3. 分层展示架构
```
┌─────────────────────────┐
│     总底池: 1600        │  ← 主池显示
├─────────────────────────┤
│ [主池 300] [边池1 800]  │  ← 边池可视化标签
│  3人        2人         │
└─────────────────────────┘
```

### 面试要点
- **读写分离思想在游戏状态中的应用**：`buildSidePots()` 是幂等的纯函数，可以在读操作（`GetGameState`）中安全调用而不影响写操作（`resolveWinner`）。用局部变量承接结果，不污染游戏引擎的持久状态。
- **信息可视化的层级设计**：边池本质上是一个"资金分配结构"，用颜色编码 + 数量指示器 + 交互提示（hover tooltip）三层来递进展示，比纯文字列表更符合游戏场景的快速认知需求。
- **CSS 自定义属性（CSS Variables）驱动动态主题**：每个边池标签的颜色通过 `style.setProperty('--pot-bg', ...)` 动态注入，实现了"一套 CSS 规则 + N 套颜色配置"的可扩展设计。

---

## 问题 20：筹码耗尽的玩家无法继续游戏，缺少买入机制和资金追踪

### 现象
当玩家筹码归零后，只能看着其他人玩，没有任何方式重新获得筹码。也没有记录每个人的买入历史，无法在线下结算时知道谁欠谁多少钱。

### 根因分析
1. **只有初始买入**：`AddPlayer` 时一次性给定 `chips`，此后没有任何增加筹码的途径。
2. **缺乏资金审计链**：游戏引擎只维护当前筹码 `Chips`，不记录累计投入 `TotalBuyIn`，无法计算盈亏。
3. **前端无感知**：筹码为 0 的玩家在等待阶段只显示 `💰 0`，没有引导性的买入入口。

### 解决方案

#### 1. 数据模型扩展 — `Player` 增加资金追踪字段

```go
type BuyInRecord struct {
    Amount    int   `json:"amount"`
    Timestamp int64 `json:"timestamp"`
}

type Player struct {
    // ... 原有字段 ...
    TotalBuyIn   int            `json:"totalBuyIn"`   // 累计买入总额
    BuyInCount   int            `json:"buyInCount"`    // 买入次数
    BuyInHistory []BuyInRecord  `json:"-"`             // 买入历史（不广播）
}
```

每次 `AddPlayer` 和 `BuyIn` 时写入记录，`profit = Chips - TotalBuyIn` 实时可算。

#### 2. 游戏引擎 — `BuyIn` 方法的安全约束

```go
func (g *TexasHoldem) BuyIn(playerID string, amount int) error {
    // 1. 只允许筹码为 0 时买入（防止"无限续命"）
    // 2. 只允许非游戏进行中买入（防止中途改变筹码量影响边池计算）
    // 3. 买入后重置 Folded 状态，以便参与下一局
}
```

关键设计：**买入时机卡口** — 必须在 `PhaseWaiting` 或 `PhaseShowdown` 阶段，否则边池的 `buildSidePots` 会因为筹码量变化而产生不一致。

#### 3. 前端交互 — 多入口买入弹窗

买入入口覆盖三个场景：
- **等待阶段**：底部栏的"准备"按钮替换为"💰 买入筹码"
- **摊牌阶段**：结算信息条旁出现"💰 买入"按钮
- **弹窗内容**：显示累计买入/次数/当前盈亏 + 预设金额（0.5x / 1x / 2x 默认买入额）+ 自定义输入

#### 4. 全局盈亏可视化

座位名片上显示每个玩家的实时盈亏（绿色正 / 红色负），方便所有人掌握牌局财务状态。

### 面试要点
- **游戏内资金安全的"时机卡口"设计**：买入操作必须在安全的游戏阶段执行。如果允许在 `PhaseFlop` 等阶段买入，会导致边池计算（`buildSidePots` 依赖 `TotalBet`）与实际筹码不一致，产生结算错误。这是一种"事务隔离"思想在游戏引擎中的应用。
- **审计链设计（Audit Trail）**：`BuyInHistory` 记录每次买入的时间和金额，`TotalBuyIn` 作为冗余字段加速查询。这种"明细 + 汇总"双层设计在金融系统中很常见，面试中可以延伸讨论事件溯源（Event Sourcing）模式。
- **多入口一致性**：买入弹窗在等待阶段和摊牌阶段都可触发，复用同一个 `showBuyinModal()` 函数，保证逻辑一致。这体现了 UI 组件的"单一数据源"原则。

---

## 问题 21：发牌动效单一与座位布局遮挡荷官问题

### 现象
1. 原本的发牌动画只从屏幕上方固定位置飞出，且全场只有主视角玩家有发牌动效，其他玩家只是简单出现牌背。
2. 在多人局中，位于牌桌正上方的玩家座位会直接遮挡位于牌桌上半部分的"荷官"图片，导致视觉元素交叠，不够美观。

### 根因分析
1. **动画起始点硬编码**：CSS 中的 `@keyframes` 被写死，无法根据每个座位不同的物理位置来动态计算相对发牌的起点（即荷官所在位置）。
2. **布局算法不够灵活**：预设的坐标数组 `seatLayoutPresets` 按照简单的等分椭圆进行排列，没有考虑到特定区域（顶部中央）有重要视觉元素（荷官）不可被遮挡。

### 解决方案

#### 1. 布局重构（避开中心位）
重新设计各个座位的坐标数组，特别是对 `seatLayoutPresets` 中的顶部坐标进行侧移分布，完全移除 `P.top` 在多人局的使用：
- 引入 `P.topCenterLeft` 和 `P.topCenterRight`
- 所有布局预设中将位于 `top: 60px` 绝对居中的点移除，给荷官留出专属的展示空间。

#### 2. CSS 变量驱动相对轨迹动画
在发牌时，前端根据荷官的绝对坐标（`dealerX`, `dealerY`）与目标座位的坐标（`destX`, `destY`），计算出两者在相对坐标系下的位移差。
通过内联样式将位移差注入 CSS 变量（`--startX`, `--startY`）：
```javascript
cardEl.style.setProperty('--startX', `${dealerX - destX}px`);
cardEl.style.setProperty('--startY', `${dealerY - destY}px`);
```
CSS 中的 `@keyframes` 使用变量进行 `translate` 计算：
```css
@keyframes cardDeal {
    0% {
        transform: translate(var(--startX, 0), var(--startY, -100px)) scale(0.3) rotate(-10deg);
        opacity: 0;
    }
    /* ... 飞入自身坐标 (0,0) */
    100% {
        transform: translate(0, 0) scale(1) rotate(0deg);
    }
}
```

### 面试要点
- **CSS Variable 的威力**：利用 CSS 自定义属性将 JS 中的数学计算（相对坐标差）与 CSS 动画（Keyframes）解耦，使得成百上千张不同终点的牌可以复用同一个 `@keyframes`。
- **基于数据驱动的视觉布局**：通过数组配置 `seatLayoutPresets` 而非复杂的纯 CSS Flex 来精确掌控扑克桌上每个玩家的具体方位，规避重要 UI 元素的互相遮挡。

---

## 问题 22：前端交付优化（飞牌动画、卡牌背面与聊天框UI）

### 现象
1. 发牌飞行动画过于平淡，缺乏视觉张力和动感。
2. 卡牌背面背景过于复杂（重复圆锥渐变），视觉上不够优雅和现代化。
3. 聊天框仅仅是一行纯文本列表，无法区分自己、他人和系统消息的视觉层级。

### 根因分析
前端在第一版实现时优先满足了功能可用性，但欠缺动效体验和现代聊天 UI 常见的设计模式（如气泡、左右对齐、毛玻璃模糊）。

### 解决方案

#### 1. 飞牌动画强化 (720度空翻)
在 `@keyframes cardDeal` 中加入了缩放和旋转机制：
- 初始帧从 `scale(0)` 并且 `rotate(-720deg)` 开始。
- 结束帧回归 `scale(1) rotate(0deg)`。
- 通过三次贝塞尔曲线 `cubic-bezier(0.34, 1.56, 0.64, 1)`（带有一点回弹效果）让发牌的过程更具物理抛射感。

#### 2. 卡牌背面重构 (极简紫韵)
舍弃了过于厚重的复杂图案，改为清爽的紫金色系：
- 使用简单的对角线渐变 `linear-gradient(135deg, #5B37B7 0%, #391E7E 100%)`。
- 在中心区域利用 `::after` 伪元素放置一个巨大、低透明度的 `♠` (黑桃) 符号作为水印，更具德扑专业氛围。

#### 3. 聊天框全面重制 (气泡布局)
为所有发出的消息增加气泡包裹和时间戳：
- 根据发送者是否等于自己的名称，动态分配 `.me`（右侧对齐）、`.other`（左侧对齐）、`.system` 样式。
- 每条消息被包裹在带 `backdrop-filter: blur(8px)` 的 `.bubble` 元素中。
- `me` 为紫色背景并切平右上角，`other` 为深色半透明背景并切平左上角，`system` 使用琥珀色提示框样式。

### 面试要点
- **微动效与用户体验**：讲解如何通过短短的 CSS 关键帧动画极大地改善界面反馈感（如带回弹的旋转发牌）。
- **组件结构与复用**：从平铺的文本列表，改造成带有时间戳、气泡背景和身份辨识的复杂 flex 布局，体现对 UI 细节的把控力。

---

## 问题 23：基于原型图的牌桌与玩家布局深度优化（沉浸式桌面）

### 现象
在初步实现坐标映射后，牌桌在宽屏下显得不够饱满（长宽占比较小），且玩家座位完全位于牌桌外围，与真实德扑游戏的原型图（玩家头部贴近桌边、手牌部分在桌面内交叠）在沉浸感上有差距。

### 根因分析
1. **牌桌尺寸保守**：之前 `.poker-table` 设置为 `800x400`（相对于 `1200x600` 的逻辑画布），导致四周留白过多。
2. **绝对坐标系不够贴合**：原坐标系将 9 个座位按标准的数学椭圆均匀分布在 `1200x600` 边缘，没考虑玩家 UI 元素（头像和手牌）与牌桌视觉边界的交会关系。
3. **卡牌布局与 DOM 顺序冲突**：由于原 `seat` 是基于 Flex 的 `column` 或 `row-reverse`，手牌平铺且未做负边距叠放，导致视觉上过于松散，且无法根据玩家所在的左右方位动态调整牌朝向桌子中心。

### 解决方案
1. **放大牌桌并重置锚点**：
   - 将 `.poker-table` 从 `800x400` 放大到 `1060x480`。
   - 调整 `.pot-area`、`.community-cards` 和 `.table-notice-layer` 的绝对 `top` 坐标，使其在放大的牌桌中保持垂直居中和合理间距。
2. **精细化重构 9 人坐标字典 (P)**：
   - 将所有座位的绝对坐标内收到牌桌边缘内侧（例如，左侧 x=100，右侧 x=1100，底部 y=510）。
   - 彻底梳理 `layout` 属性，统一分为 `left`（头像在左，牌在右伸向中心）和 `right`（牌在左伸向中心，头像在右）。
3. **CSS 负边距交叠特效**：
   - 利用 `.seat-cards .poker-card { margin-left: -20px; }` 和 `:first-child { margin-left: 0; }` 实现真实的底牌层叠效果，不仅节省空间，还大幅提升了视觉质感。

### 面试要点
- **绝对定位与响应式缩放的结合**：如何在固定比例的画布中，通过精密计算实现 UI 元素（特别是复杂组件）与背景图片的像素级贴合。
- **Flexbox 高级排版应用**：利用 `flex-direction: row` 和 `row-reverse` 结合 DOM 渲染顺序，优雅地解决对称布局中的元素镜像问题。

## 问题 23：两人对战（Heads-Up）筹码不守恒 & 盲注位错误

### 现象
两人对战多局后，阿祖盈亏 -1000，jules 盈亏 +990，两者之和为 -10 而非 0，看起来有 10 个筹码凭空消失了。同时结算消息仍显示底池总额（如"赢得 1210 筹码"）而非净赢。

### 根因分析
经过完整的代码审计，发现以下问题：

1. **Heads-Up 盲注位置不符合标准规则**：
   - 代码中小盲位 = `nextActive(DealerIdx)`，大盲位 = `nextActive(sbIdx)`
   - 两人时，庄家反而成了大盲，这违反了标准德州扑克规则（两人时庄家=小盲）
   - 同时翻牌前行动顺序也错了（应该是小盲/庄家先行动）
   - 这导致了盲注差额在某些弃牌场景中表现为筹码"消失"

2. **盲注不足时未标记 All-In**：
   - `placeBet` 会自动截断到玩家剩余筹码（`if amount > p.Chips { amount = p.Chips }`）
   - 但下完盲注后如果筹码恰好归零，没有设置 `AllIn = true`
   - 导致该玩家既无法行动（被 `nextActivePlayerIdx` 跳过），又不被视为 All-In
   - 在边池计算中可能出现意外行为

3. **结算消息显示底池总额而非净赢**：
   - 弃牌赢的场景显示 `g.Pot`（包含自己投入的钱）
   - 摊牌赢的边池分配也显示从边池获得的总金额 `won`（包含自己的投入）
   - 用户看到的"赢得"金额与盈亏 `profit` 数值不匹配，造成困惑

### 解决方案

1. **修复 Heads-Up 盲注规则**：
```go
if len(activePlayers) == 2 {
    // Heads-Up：庄家是小盲，翻牌前庄家先行动
    sbIdx = g.DealerIdx
    bbIdx = g.nextActivePlayerIdx(g.DealerIdx)
} else {
    sbIdx = g.nextActivePlayerIdx(g.DealerIdx)
    bbIdx = g.nextActivePlayerIdx(sbIdx)
}
```

2. **盲注后 All-In 检查**：
```go
if g.Players[sbIdx].Chips == 0 {
    g.Players[sbIdx].AllIn = true
}
if g.Players[bbIdx].Chips == 0 {
    g.Players[bbIdx].AllIn = true
}
```

3. **结算消息改为净赢**：记录每位玩家本局 `TotalBet`，结算时用 `won - playerTotalBets[id]` 计算净赢。

4. **加入筹码守恒验证**：每局结算后自动检查 `Σ(玩家筹码) == 结算前筹码+底池`，不等时输出详细日志。

### 面试要点
- **筹码守恒（不变量维护）**：在金融/游戏系统中，资金/筹码的守恒是最基本的不变量。通过运行时断言（Runtime Assertion）及时发现问题。
- **Heads-Up 特殊规则**：德州扑克两人对战时盲注和行动顺序的特殊规则，展示对业务规则的深入理解。
- **边池算法的正确性证明**：通过数学归纳法证明分层边池的总额一定等于底池总额，确保不丢不多。
- **可观测性（Observability）**：通过结构化日志在生产环境中监控关键不变量，快速定位问题。

---

## 问题 24：游戏中途新玩家加入破坏正在进行的牌局

### 现象
游戏进行中有新玩家加入房间时，牌局出现异常：新玩家被计入活跃玩家导致赢家判定错误、`nextActivePlayerIdx` 可能指向没有手牌的新玩家、以及 `EvaluateHand` 对空手牌玩家产生异常。

### 根因分析
`AddPlayer` 将新玩家 append 到 `Players` 切片末尾，默认 `Folded=false`。游戏进行中：

1. **`countActivePlayers()` 将新玩家计为活跃**：只检查 `!p.Folded`，新玩家 Folded=false 被计入，影响 `resolveWinner` 的 `activePlayers` 判断。
2. **`nextActivePlayerIdx()` 可能指向新玩家**：判断条件 `!p.Folded && !p.AllIn && p.Chips > 0` 新玩家完全满足，可能被设为 `CurrentIdx`，但他没有手牌无法操作。
3. **`resolveWinner` 对新玩家调用 `EvaluateHand`**：新玩家无手牌，评估结果异常。
4. **`len(g.Players)` 变化**：影响 `nextActivePlayerIdx` 中环形遍历的 `n`。

### 解决方案
游戏进行中加入的新玩家，标记为 `Folded=true`（旁观者），下一局才正式参与：

```go
func (g *TexasHoldem) AddPlayer(id, name string, chips int) error {
    // ...
    folded := false
    if g.RoundStarted && g.Phase != PhaseWaiting {
        folded = true // 游戏进行中，新玩家旁观当前局
        log.Printf("游戏进行中，玩家 %s 加入为旁观者", name)
    }
    g.Players = append(g.Players, &Player{
        Folded: folded,
        // ...
    })
}
```

### 面试要点
- **切片动态增长对索引的影响**：Go 切片 append 后 `len` 变化，所有基于 `len(g.Players)` 的循环逻辑都会受影响。在游戏引擎中，运行时修改核心数据结构需要极其谨慎。
- **"旁观者"模式设计**：通过复用 `Folded` 字段（而非新增状态枚举），用最小的改动实现"可进入但不参与当前局"的语义。权衡了简洁性和语义精确性。
- **不变量保护**：游戏进行中的核心不变量是"参与本局的玩家集合不变"，新玩家加入时必须排除在当前局之外。

---

## 问题 25：玩家退出重进后筹码被重置为默认买入值

### 现象
玩家在游戏进行中断线超过重连窗口（5秒），被从游戏中移除后重新加入房间，筹码被重置为房间默认买入值（如 1000），之前的盈亏记录全部丢失。

### 根因分析
当 `delayedDisconnect` 超时后调用 `performLeave` → `LeaveRoom` → `RemovePlayer`，玩家从 `Players` 中被彻底删除。重新加入时：

1. `handleJoinRoom` 中 `HasPlayer(playerID)` 返回 false（已被移除）
2. 新生成 playerID，走 `JoinRoom` → `AddPlayer(client.ID, client.Name, r.BuyIn)` 路径
3. 筹码被设为默认买入值 `r.BuyIn`，`TotalBuyIn` 和 `BuyInCount` 从 1 开始计

### 解决方案
在 Room 层新增 `LeftPlayers map[string]*PlayerSnapshot` 缓存，离开时保存、重进时恢复：

```go
// LeaveRoom 时保存快照
snapshot := r.Game.GetPlayerSnapshot(clientID)
if snapshot != nil {
    r.LeftPlayers[snapshot.Name] = snapshot
}

// JoinRoom 时按名字恢复
if snapshot, ok := r.LeftPlayers[client.Name]; ok {
    r.Game.AddPlayer(client.ID, client.Name, snapshot.Chips)
    r.Game.RestorePlayerBuyIn(client.ID, snapshot.TotalBuyIn, snapshot.BuyInCount, snapshot.BuyInHistory)
    delete(r.LeftPlayers, client.Name)
}
```

### 面试要点
- **数据生命周期管理**：玩家数据不应该随连接断开而立即销毁。通过"快照缓存"延长数据生命周期，实现跨会话的状态恢复。
- **按名字恢复 vs 按 ID 恢复**：选择按名字匹配是因为 playerID 在重连失败后会重新生成，但名字是用户输入的稳定标识。权衡了安全性（可能重名）和易用性。
- **缓存清理策略**：`LeftPlayers` 随房间销毁而清理，不会无限增长。可以延伸讨论 TTL 过期、LRU 淘汰等更复杂的缓存策略。

---

## 问题 26：摊牌亮牌规则不符合德州扑克惯例（强制亮牌 & 弃牌者无法 show）

### 现象
1. 当所有对手都弃牌只剩一人赢时（弃牌赢），赢家的手牌被强制展示给所有人，不符合德州扑克规则（赢家应有权选择不亮牌）。
2. 已弃牌的玩家在摊牌阶段无法选择展示自己的手牌（show），缺少社交互动。

### 根因分析
`GetGameState` 中手牌发送逻辑：
```go
if g.Phase == PhaseShowdown && !p.Folded && len(p.Hand) > 0 {
    pm["hand"] = CardsToJSON(p.Hand)  // 强制展示所有未弃牌玩家的牌
}
```

问题：
1. **不区分弃牌赢和比牌赢**：无论对手是全部弃牌还是到了河牌摊牌，赢家的牌都被强制展示。
2. **弃牌者被排除**：`!p.Folded` 条件完全排除了弃牌玩家，没有主动 show 的机会。
3. **缺少 show_hand 机制**：没有消息类型和后端方法支持玩家主动选择亮牌。

### 解决方案

**后端新增 `FoldWin` 和 `ShownHands` 字段**：

```go
type TexasHoldem struct {
    FoldWin    bool            // 弃牌赢标志
    ShownHands map[string]bool // 主动亮牌的玩家集合
}
```

**手牌发送逻辑改为三种情况**：
```go
if g.FoldWin {
    // 弃牌赢：只展示主动 show 的玩家的牌
    if g.ShownHands[p.ID] { pm["hand"] = CardsToJSON(p.Hand) }
} else if !p.Folded {
    // 比牌赢：未弃牌者强制展示
    pm["hand"] = CardsToJSON(p.Hand)
} else if g.ShownHands[p.ID] {
    // 已弃牌但主动 show
    pm["hand"] = CardsToJSON(p.Hand)
}
```

**前端添加"亮牌"按钮**：
- 弃牌赢时赢家可选择亮牌（金色按钮 👁️）
- 已弃牌玩家也可选择 show 自己的手牌
- 点击后发送 `{ type: "show_hand" }`，后端记录并广播更新

### 面试要点
- **游戏规则的精确建模**：德州扑克中"弃牌赢"和"比牌赢"是两种完全不同的结算模式，需要在数据模型中明确区分（`FoldWin` 标志），而不是用同一套逻辑处理。
- **"权限"与"选择"的设计**：亮牌是一种权限（只有在摊牌阶段且持有手牌才能行使），同时也是一种选择（可以选择不亮）。通过 `ShownHands` 集合实现"按需亮牌"的语义。
- **WebSocket 双向通信的增量更新**：show_hand 只改变了 `ShownHands` 集合，然后通过 `BroadcastGameState` 将完整状态重新推送。这种"全量推送"的简单模型适合小规模游戏，但可以延伸讨论增量推送（delta sync）在大规模系统中的必要性。

---

## 问题 27：游戏中途玩家离线导致索引错位和游戏卡死

### 现象
游戏进行中有玩家断线并超过重连窗口后，`RemovePlayer` 直接从 `Players` 切片中删除该玩家，导致：
1. `DealerIdx`、`CurrentIdx` 等索引指向错误的玩家
2. 如果移除的是当前行动者，游戏卡死在等待一个不存在的玩家操作

### 根因分析
原 `RemovePlayer` 不区分游戏是否进行中，直接执行切片删除：
```go
g.Players = append(g.Players[:i], g.Players[i+1:]...)
```
这会导致 `i` 之后的所有玩家索引左移一位，但 `DealerIdx` 和 `CurrentIdx` 没有相应调整。

### 解决方案
引入 `Offline` 标志，游戏进行中不直接删除，只标记离线：

```go
if g.RoundStarted && g.Phase != PhaseWaiting {
    p.Offline = true
    p.Folded = true  // 自动弃牌
    // 如果是当前行动者，推进到下一个玩家
    if g.Players[g.CurrentIdx].ID == id {
        g.moveToNext()
    }
    return
}
```

局间调用 `cleanupOfflinePlayers()` 真正移除离线玩家并重建索引。

### 面试要点
- **延迟删除模式（Soft Delete）**：在运行时不安全删除，而是标记后延迟到安全时机处理。这是数据库、缓存、游戏引擎中的通用模式。
- **索引稳定性**：当核心算法依赖数组索引时，运行时修改数组大小是危险操作。通过 Offline 标记保持数组稳定，避免了索引修正的复杂性。
- **自动代理行为**：离线玩家的行为由系统代理（自动弃牌），确保游戏流程不被阻塞。可延伸讨论 AI 托管、超时自动弃牌等更复杂的代理策略。

---

## 问题 28：服务在远程服务器上频繁崩溃且无法自动恢复

### 现象
部署到远程 Linux 服务器后，`poker-linux` 进程经常无故消失。用户访问时发现服务不可用，需要手动 SSH 到服务器重新启动。问题在高并发（多人同时操作）或长时间运行后更容易出现。

### 根因分析

1. **启动方式脆弱**：使用 `nohup ./poker-linux &` 启动，这只是把进程放到后台运行，**没有任何守护和重启机制**。进程因 panic、OOM、信号中断等原因退出后不会自动恢复。

2. **缺少优雅关闭**：直接使用 `http.ListenAndServe()`，收到 SIGTERM 时立即退出，正在处理中的 WebSocket 连接和 HTTP 请求被粗暴断开，可能导致客户端状态异常。

3. **缺少 HTTP 超时配置**：默认的 `http.Server` 没有设置 `ReadTimeout`/`WriteTimeout`/`IdleTimeout`，慢连接或恶意连接可能耗尽文件描述符导致服务不可用。

4. **无健康检查端点**：没有简单的方式判断服务是否存活，监控和自动化运维工具无法探测服务状态。

### 解决方案

**1. Go 层 — 优雅关闭 + HTTP 超时 + 健康检查：**

```go
server := &http.Server{
    Addr:         ":" + port,
    Handler:      mux,
    ReadTimeout:  15 * time.Second,
    WriteTimeout: 15 * time.Second,
    IdleTimeout:  60 * time.Second,
}

// 优雅关闭：监听 SIGINT/SIGTERM
go func() {
    sigCh := make(chan os.Signal, 1)
    signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
    sig := <-sigCh
    log.Printf("收到信号 %v，开始优雅关闭...", sig)
    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer cancel()
    server.Shutdown(ctx)
}()

// 健康检查端点
mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
    w.Write([]byte(`{"status":"ok"}`))
})
```

**2. 运维层 — systemd 守护进程：**

```ini
[Unit]
Description=Texas Holdem Poker Server
After=network.target

[Service]
Type=simple
WorkingDirectory=/root/dp
ExecStart=/root/dp/poker-linux
Restart=always          # 崩溃后总是自动重启
RestartSec=3            # 重启间隔 3 秒
StartLimitInterval=60   # 60 秒内最多重启 10 次
StartLimitBurst=10
StandardOutput=append:/root/dp/server.log
StandardError=append:/root/dp/server.log
Environment=PORT=8080
LimitNOFILE=65536       # 提高文件描述符上限
KillSignal=SIGTERM      # 发送 SIGTERM 触发优雅关闭
TimeoutStopSec=15       # 等待 15 秒后强制 kill

[Install]
WantedBy=multi-user.target
```

**关键配置解读：**
- `Restart=always` + `RestartSec=3`：进程退出后 3 秒自动重启，无论退出码是什么
- `StartLimitInterval=60` + `StartLimitBurst=10`：防止无限重启循环（60 秒内最多 10 次）
- `KillSignal=SIGTERM` + `TimeoutStopSec=15`：配合 Go 的 graceful shutdown，先发 SIGTERM，等 15 秒后 SIGKILL
- `LimitNOFILE=65536`：WebSocket 长连接场景需要足够的文件描述符
- `systemctl enable poker`：开机自启动

### 面试要点
- **进程守护的层次**：从 `nohup &`（无守护） → `supervisor`（第三方） → `systemd`（内核级），不同方案的可靠性递增。systemd 是 Linux 原生的 init 系统，最可靠且零依赖。
- **优雅关闭（Graceful Shutdown）**：`http.Server.Shutdown()` 会停止接受新连接、等待已有连接处理完毕，配合 `context.WithTimeout` 设置最大等待时间。这是生产级 Go 服务的标配。
- **防御性 HTTP 配置**：`ReadTimeout`/`WriteTimeout` 防止慢速攻击（Slowloris），`IdleTimeout` 及时释放空闲连接资源。WebSocket 场景需要注意 `WriteTimeout` 不能太短。
- **健康检查设计**：`/health` 端点用于 systemd Watchdog、负载均衡器健康探测、Prometheus 监控等。可以延伸讨论深度健康检查（检查数据库连接、内存使用等）vs 浅层 liveness 检查。
- **重启策略与熔断**：`StartLimitBurst` 防止"启动→崩溃→重启→崩溃"的无限循环，类似于微服务中的熔断器（Circuit Breaker）模式。

---

## 问题 29：并发读写 Map 导致 Go Runtime Fatal Crash（不可 recover）

### 现象
多人同时操作（特别是语音通话相关操作）时，服务端突然崩溃退出，日志中出现 `fatal error: concurrent map read and map write`，且 `defer recover()` 无法捕获。

### 根因分析
`handleVoiceJoin` 和 `handleVoiceLeave` 直接遍历 `r.Clients` map：

```go
for id, client := range r.Clients {  // ← 没有加锁！
    client.SendFunc(...)
}
```

Go 的 map 不是并发安全的。当一个 goroutine 在遍历 map 的同时，另一个 goroutine 在修改 map（比如有玩家加入/离开房间修改 `r.Clients`），Go runtime 会检测到竞态条件并直接抛出 `fatal error`。

**关键点**：Go 的 map 并发读写触发的是 `fatal error`（不是 `panic`），`defer recover()` **无法捕获**，进程必死。这是 Go 语言层面的设计决策，目的是防止数据损坏后继续运行。

### 解决方案
用 Room 已有的 `BroadcastToClients` 方法（内部有 `r.mu.RLock()` 保护）替代直接遍历：

```go
r.BroadcastToClients(func(id string, client *room.Client) {
    if id != myID {
        client.SendFunc(map[string]interface{}{...})
    }
})
```

同时给 `readPump`、`writePump`、`handleMessage` 入口都添加了 `defer recover()` 保护，捕获可能的 nil pointer 等常规 panic（虽然无法捕获 map 并发崩溃，但能防住其他类型的 panic）。

### 面试要点
- **Go map 并发读写是 fatal（不可 recover）**：这是 Go 和 Java/Python 的关键区别。Java 的 HashMap 并发读写最多导致数据错乱，Go 直接杀进程。
- **`recover` 的局限性**：只能捕获 `panic`，无法捕获 `fatal error`（map 并发、栈溢出、内存不足等）。
- **防御性编程**：即使 map 并发问题已修复，仍然给每个 goroutine 加 recover 作为兜底——万一有其他未预料的 panic。
- **锁的粒度设计**：使用 `BroadcastToClients` 封装锁逻辑，比在每个调用处手动加锁更安全，也更不容易遗漏。

---

## 问题 30：HTTP WriteTimeout 导致 WebSocket 长连接被误杀

### 现象
游戏空闲 15 秒以上（没有任何人操作）后，WebSocket 连接被服务端断开，客户端尝试重连。在网络条件差的场景下可能导致频繁断线重连。

### 根因分析
`http.Server` 设置了 `WriteTimeout: 15 * time.Second`：

```go
server := &http.Server{
    WriteTimeout: 15 * time.Second,  // ← 对 WebSocket 长连接是致命的
}
```

`WriteTimeout` 是从 HTTP 请求 handler 开始到写完响应的整体超时。但 WebSocket 连接被 Upgrade 后，底层的 TCP 连接仍受 `http.Server` 的 `WriteTimeout` 限制。如果超过 15 秒没有向连接写入数据，`net/http` 会强制关闭连接。

### 解决方案
移除 `WriteTimeout`（设为 0 即无超时），改用 `gorilla/websocket` 自身的 per-message write deadline（在 `writePump` 中按需设置）。同时将 `IdleTimeout` 从 60 秒提高到 120 秒：

```go
server := &http.Server{
    Addr:        ":" + port,
    Handler:     mux,
    ReadTimeout: 15 * time.Second,
    IdleTimeout: 120 * time.Second,
    // WriteTimeout 不设置（默认 0 = 无超时），兼容 WebSocket 长连接
}
```

### 面试要点
- **HTTP Server 超时配置与 WebSocket 的冲突**：`WriteTimeout` 是为短生命周期的 HTTP 请求设计的。WebSocket 是长连接，空闲期可能很长，不应受此限制。
- **超时的分层设计**：HTTP 层用 `ReadTimeout` 防慢速攻击，WebSocket 层用 `SetWriteDeadline` 做 per-message 超时，应用层用心跳检测存活。三层各司其职。
- **可以延伸讨论**：WebSocket 心跳机制（Ping/Pong）、Nginx 代理 WebSocket 时的 timeout 配置、以及 keepalive 策略。

---

## 问题 31：服务崩溃/重启后牌局状态完全丢失（状态持久化方案）

### 现象
服务因任何原因重启后（崩溃、手动重启、部署更新），所有正在进行的房间和牌局数据全部丢失。玩家需要重新创建房间、重新买入，进行中的牌局无法恢复。

### 根因分析
所有游戏数据（房间列表、牌局状态、玩家筹码、手牌、牌组等）全部存储在内存中：
- `RoomManager.Rooms` — 内存 map
- `TexasHoldem` 的所有字段 — 内存结构体
- `Room.Clients` — 内存 map

进程一退出，一切归零。

### 解决方案

#### 架构设计：本地文件持久化 + Debounce + Atomic Write

选择本地 JSON 文件而非 Redis/数据库，因为场景是单机小规模：

```
状态变更 → Debounce(200ms) → JSON序列化 → 写临时文件 → atomic rename → 完成
  
服务启动 → 检测 state.json → 反序列化 → 恢复所有房间和牌局 → 等待客户端重连
```

#### 1. 状态管理器（`internal/state/state.go`）

**核心能力**：
- **SaveStateDebounced**：200ms 防抖合并多次保存，避免高频操作时反复刷盘
- **SaveState**：原子写入（先写 `.tmp` 再 `os.Rename`），防止写到一半崩溃导致文件损坏
- **LoadState**：启动时自动检测并恢复状态，超过 24 小时的状态文件自动丢弃

#### 2. 全量快照序列化

需要序列化的数据包括：
- 所有房间的配置（ID、名称、盲注、买入等）
- 游戏引擎完整状态（玩家、手牌、公共牌、底池、牌组剩余牌、阶段、各种索引）
- 离开玩家的筹码快照（用于后续恢复）

**关键技术点**：
```go
// CaptureSnapshot 捕获游戏引擎状态（包括手牌和牌组）
func (g *TexasHoldem) CaptureSnapshot() interface{} {
    // 序列化 Players（包括 Hand）
    // 序列化 Community（公共牌）
    // 序列化 Deck.cards（剩余牌组）—— 保证恢复后发牌顺序一致
    // 序列化 ShownHands、SidePots 等
}

// RestoreFromSnapshot 从快照恢复
func (g *TexasHoldem) RestoreFromSnapshot(snap interface{}) {
    // 通过 JSON marshal/unmarshal 做类型转换（避免循环依赖）
    // 恢复所有字段，包括重建 Deck 对象
}
```

#### 3. 触发时机

在 Hub 层每次状态变更后触发保存：
```go
hub.OnStateChange = func() {
    stateManager.SaveStateDebounced(roomManager)
}
```

覆盖所有关键操作：加入/离开房间、准备、开始游戏、玩家动作、买入、下一局、亮牌。

#### 4. 优雅关闭时立即保存

```go
// 收到 SIGTERM 后，关闭前立即保存（不走 debounce）
sig := <-sigCh
stateManager.SaveState(roomManager)  // 同步保存
server.Shutdown(ctx)
```

#### 5. 客户端重连恢复流程

```
服务重启 → 加载 state.json → 恢复所有房间（无 WebSocket 连接）
  ↓
客户端发现连接断开 → 自动重连 → 发 join_room（带 playerId）
  ↓
服务端：HasPlayer(playerId) = true → 走重连路径 → 恢复 WebSocket 连接
  ↓
BroadcastGameState → 客户端收到完整游戏状态 → 无缝恢复
```

### 面试要点
- **状态持久化的权衡**：文件 vs Redis vs 数据库。小规模单机场景用文件最合适（零依赖、零延迟）。扩展到多机部署时才需要 Redis。
- **原子写入（Atomic Write）**：先写临时文件再 rename，利用文件系统的 rename 原子性保证不会出现"写一半"的损坏文件。这是 Redis RDB、etcd snapshot 等系统的标准做法。
- **Debounce 合并写入**：游戏中一次操作可能触发多次状态变更（DoAction → BroadcastGameState），用 200ms debounce 合并为一次写入，减少磁盘 IO。
- **JSON 跨包类型转换**：通过 `json.Marshal` → `json.Unmarshal` 做类型转换，避免包间的循环依赖。虽然有性能开销，但对于低频的状态保存操作完全可接受。
- **可以延伸讨论**：WAL（Write-Ahead Log）模式、Event Sourcing、CQRS、以及大型游戏服务器的状态同步方案（如帧同步 vs 状态同步）。

---

## 问题 32：摊牌阶段赢家牌力信息被强制泄露（隐私保护缺陷）

### 现象
牌局结算时，即使赢家不想亮牌（show hand），其他玩家仍能看到赢家的手牌和牌力名称（如"三条""同花"等）。在真实德州扑克规则中，只有弃牌赢时赢家才可以选择不亮牌；但如果是比牌到摊牌，赢家通常需要亮牌。然而在小型朋友局场景下，玩家更希望有隐私控制权——即使比牌赢也可以选择不展示手牌。

### 根因分析
`GetGameState` 方法中有两处强制泄露：

**1. 手牌强制展示**（第 882-884 行）：
```go
} else if !p.Folded {
    // 比牌赢：未弃牌的玩家强制展示
    pm["hand"] = CardsToJSON(p.Hand)
}
```
只要是非弃牌赢（`FoldWin == false`），所有未弃牌玩家的手牌都会被广播给所有人，无论玩家是否愿意。

**2. 牌力评估强制展示**（第 938 行）：
```go
shouldEval := (!p.Folded && len(p.Hand) > 0) || (g.ShownHands[p.ID] && len(p.Hand) > 0)
```
所有未弃牌有手牌的玩家的牌力名称（`rankName`）都会被发送给前端。即使不展示手牌，光看牌力名称（如"同花顺"）就暴露了信息。

**3. 赢家判定依赖泄露数据**：
前端从 `evaluations` 中找最高分来标记赢家高亮。如果不发 evaluations，赢家高亮也会失效。

### 解决方案

#### 1. 统一亮牌控制逻辑
不再区分弃牌赢/比牌赢，摊牌阶段一律只展示主动亮牌（`ShownHands`）的玩家手牌和牌力：

```go
// 手牌：只有自己和主动亮牌的人可见
if p.ID == playerID {
    pm["hand"] = CardsToJSON(p.Hand)
} else if g.Phase == PhaseShowdown && g.ShownHands[p.ID] {
    pm["hand"] = CardsToJSON(p.Hand)
}

// 牌力评估：只发自己和主动亮牌的人的评估
if p.ID == playerID || g.ShownHands[p.ID] {
    result := EvaluateHand(p.Hand, g.Community)
    evaluations = append(evaluations, ...)
}
```

#### 2. 后端显式传递赢家 ID
新增 `WinnerIDs []string` 字段，在 `resolveWinner` 中记录：

```go
type TexasHoldem struct {
    WinnerIDs  []string `json:"-"` // 本局赢家 ID 列表
}
```

通过 `GetGameState` 直接返回 `"winnerIds": g.WinnerIDs`，前端不再需要从 evaluations 推断赢家。

#### 3. 前端适配
- 赢家高亮改为使用后端返回的 `winnerIds`（而非 evaluations 最高分）
- 亮牌按钮对所有有手牌的玩家开放（不再区分弃牌赢/比牌赢）

### 面试要点
- **信息泄露与最小权限原则**：后端应该只返回客户端有权看到的数据。即使前端不显示某些字段，只要数据在网络包中，用户就能通过 DevTools 看到。安全应在服务端做，而非依赖前端隐藏。
- **游戏规则的产品化决策**：正式赛事中比牌赢必须亮牌，但朋友局场景更重视趣味性和隐私。技术方案需要为产品需求服务。
- **前后端职责分离**：赢家判定逻辑从前端推断迁移到后端显式传递（`winnerIds`），避免前端因为数据缺失（不再广播所有 evaluations）而功能失效。
- **可以延伸讨论**：德州扑克的"摊牌顺序"规则（最后加注者先亮牌）、WebSocket 数据过滤的通用模式（per-player state view）。

## 问题 32：部署后远程服务出现本地的僵尸房间

### 现象
部署到远程服务器后，打开远程服务竟然看到了本地服务的房间列表。进入房间后无法开始游戏，因为房间的房主 ID 指向本地玩家，远程新加入的用户不是房主。

### 根因分析
项目实现了**状态持久化**功能：服务关闭时将所有房间状态（包括玩家、手牌、筹码等）序列化到 `data/state.json`，重启后自动恢复。

部署脚本在打包时（`zip -r dp.zip dp/`）只排除了 `.git/` 和 `docs/`，**没有排除 `data/` 目录**。导致本地的 `state.json` 被一起打包上传到远程服务器。远程服务启动时从这个文件恢复了本地的房间，但：

1. **没有 WebSocket 连接**：恢复的房间有玩家数据但 `Clients` map 为空（连接不可序列化）
2. **OwnerID 不匹配**：房主 ID 是本地玩家的 UUID，远程新用户的 ID 不同，无法操作
3. **房间不会自动清理**：`ListRooms` 返回所有 `RoomManager.Rooms` 中的房间，不管有没有在线连接

本质上是**有状态数据的环境隔离问题**——本地开发环境的运行时状态泄漏到了生产环境。

### 解决方案

#### 1. 部署脚本排除 data 目录
```bash
# 修改前
zip -r dp.zip dp/ -x "dp/.git/*" -x "dp/docs/*"

# 修改后
zip -r dp.zip dp/ -x "dp/.git/*" -x "dp/docs/*" -x "dp/data/*"
```

#### 2. 恢复后自动清理僵尸房间
在 `LoadState` 中增加防御性逻辑：恢复房间后启动 goroutine，30 秒后检查如果房间内仍然没有在线连接（WebSocket），则自动清除。

```go
// 启动定时清理：30秒后检查恢复的房间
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
```

### 面试要点
- **环境隔离与 CI/CD 最佳实践**：部署时应该明确区分"代码制品"和"运行时数据"。状态文件、日志、缓存等运行时数据不应被部署包携带。类似 Docker 中 `.dockerignore` 排除 `data/` 目录。
- **状态持久化的副作用**：持久化机制虽然解决了服务重启后的状态恢复问题，但也引入了"状态泄漏"风险。需要配套的清理机制（超时清除、连接检查等）。
- **防御性编程**：即使部署脚本修复了，服务端也应该有兜底逻辑。恢复的房间如果长时间无人连接，说明状态已经过期，应自动清理。
- **可以延伸讨论**：蓝绿部署中的状态迁移、有状态服务 vs 无状态服务的部署策略、12-Factor App 中"将配置存储在环境中"原则。

## 问题 33：多房间崩溃恢复链路的四个数据完整性 Bug

### 现象
Review 多房间同时进行比赛时服务器崩溃的恢复流程，发现四个潜在 Bug：
1. 恢复后摊牌阶段赢家高亮消失
2. 恢复后游戏轮次判断出错（多行动或少行动一轮）
3. 优雅关闭时 debounce 定时器与最终保存存在竞态
4. 重连后玩家仍显示"已离线"

### 根因分析

#### Bug 1：WinnerIDs 未持久化
`state` 包的 `GameEngineSnapshot` 结构体中缺少 `WinnerIDs` 字段，而 `game` 包的 `SnapshotData` 中有。两个结构通过 JSON 中转时，`winnerIds` 字段在 state 包这侧被丢弃。恢复后前端依赖 `winnerIds` 做赢家高亮，结果赢家标记消失。

#### Bug 2：ActionsInPhase 未持久化
`ActionsInPhase` 标记为 `json:"-"` 且快照中完全没有。恢复后归零。该计数器用于判断"本轮是否所有人都行动过了"——归零会导致轮次结束条件误判。

#### Bug 3：优雅关闭竞态
`SaveStateDebounced` 的 200ms 定时器可能在 `SIGTERM` 处理之后才触发，导致 `SaveState` 在 shutdown 后重复执行，此时 RoomManager 状态可能已部分清理。

#### Bug 4：重连不清除 Offline 标记
玩家断线后被标记 `Offline=true`，但 `ReconnectClient` 只替换了 WebSocket 连接，**没有清除 `Offline` 标记**。恢复后如果玩家带着 Offline 标记被持久化，重连后其他人仍然看到"已离线"状态。

### 解决方案

#### 1. 补全快照字段
在 `GameEngineSnapshot`（state 包）和 `SnapshotData`（game 包）中同步添加 `WinnerIDs` 和 `ActionsInPhase` 字段，确保两侧 JSON 序列化结构一致。

#### 2. CaptureSnapshot/RestoreFromSnapshot 补全
```go
// CaptureSnapshot 新增：
snap.ActionsInPhase = g.ActionsInPhase

// RestoreFromSnapshot 新增：
g.ActionsInPhase = snap.ActionsInPhase
```

#### 3. 优雅关闭时取消 debounce
```go
// 新增 CancelDebounce 方法
func (sm *StateManager) CancelDebounce() {
    sm.mu.Lock()
    defer sm.mu.Unlock()
    if sm.debounceTimer != nil {
        sm.debounceTimer.Stop()
        sm.debounceTimer = nil
    }
}

// main.go 关闭逻辑
stateManager.CancelDebounce()  // 先取消定时器
stateManager.SaveState(roomManager)  // 再做最终保存
```

#### 4. 重连清除 Offline 标记
```go
// 新增 SetPlayerOnline 方法
func (g *TexasHoldem) SetPlayerOnline(id string) {
    g.mu.Lock()
    defer g.mu.Unlock()
    for _, p := range g.Players {
        if p.ID == id && p.Offline {
            p.Offline = false
            return
        }
    }
}

// ReconnectClient 中调用
r.Game.SetPlayerOnline(client.ID)
```

### 面试要点
- **状态持久化的字段完整性**：快照结构如果跨包定义（`state.GameEngineSnapshot` vs `game.SnapshotData`），字段必须严格对齐。JSON 中转虽然方便避免循环依赖，但也容易遗漏字段导致数据丢失。更好的做法是共享一个接口或用 code generation 保证一致性。
- **`json:"-"` 标记的陷阱**：`ActionsInPhase` 标记为 `json:"-"` 是为了不在 WebSocket 广播中暴露内部状态，但这也导致了持久化时被跳过。解决办法是快照结构独立于广播结构，持久化时用专门的序列化路径。
- **竞态条件的系统性思考**：debounce + graceful shutdown 的竞态是典型的"异步回调 vs 同步操作"冲突。需要在关闭路径中主动取消所有异步任务。
- **可以延伸讨论**：WAL（Write-Ahead Log）vs 快照持久化的取舍、分布式系统中 checkpoint 的一致性保证、游戏服务器的状态同步模式（帧同步 vs 状态同步）。

---

## 问题 34：AI 顾问从纯本地升级为混合 LLM 架构

### 现象
AI 顾问系统虽然有完整的数学分析（蒙特卡洛模拟、手牌强度、底池赔率、对手范围推断），但生成的策略建议摘要是模板化的，读起来像"机器生成的报告"，缺乏自然语言的灵活性和个性化表达，与4种顾问风格（均衡大师/压迫之王/稳如泰山/读心专家）的性格设定脱节。

### 根因分析
原有架构是**纯本地计算**：所有分析步骤（蒙特卡洛、手牌强度百分位、底池赔率、位置分析、对手范围、操作建议）都在本地完成，最终由 `generateSummary()` 用 `fmt.Sprintf` 拼接模板字符串。

模板化摘要的局限性：
1. **表达固定** — 每种风格只有3-4个模板，相同局面永远输出相同措辞
2. **上下文理解浅** — 模板只能引用预定义的变量槽位，无法动态组合多个分析维度
3. **性格感弱** — "压迫之王"和"均衡大师"的差异仅体现在个别词汇替换，而非表达风格的根本区别

核心矛盾：**数值计算需要精确（适合本地算法），自然语言生成需要灵活（适合 LLM）**。两者混用同一套模板系统无法兼顾。

### 解决方案
采用**混合架构**：保留所有本地数值计算，仅用 LLM 替换自然语言摘要生成。

#### 架构设计原则
1. **数值层不动** — 蒙特卡洛模拟、手牌强度、底池赔率等精确计算保持纯本地（~50ms）
2. **语言层升级** — `generateSummary()` 替换为 LLM API 调用，所有计算结果作为 prompt 上下文
3. **优雅降级** — LLM 调用失败/超时 → 自动回退到原有本地模板
4. **零配置兼容** — 不设置 `LLM_API_KEY` 时完全保持原有行为

#### 新增文件：`internal/game/llm.go`
```go
// LLM 客户端 — OpenAI 兼容 API
type LLMClient struct {
    APIKey     string
    BaseURL    string // 支持 OpenAI、DeepSeek、Ollama 等
    Model      string
    Timeout    time.Duration
    httpClient *http.Client
    enabled    bool
}

// nil-safe 检查，避免空指针
func (c *LLMClient) IsEnabled() bool {
    return c != nil && c.enabled
}

// 构建结构化 prompt：将所有本地计算结果 + 风格描述喂给 LLM
func BuildAnalysisPrompt(result *AnalysisResult, snap *AnalysisSnapshot, style AdvisorStyle) string {
    // 手牌、公共牌、胜率、强度、底池赔率、对手范围、推荐操作、风格性格全部注入
}
```

#### 核心改造：`AnalyzePosition()` 步骤7
```go
// 步骤 1-6：纯本地计算（不变）
// 步骤 7：摘要生成（LLM 增强）
if llmClient != nil && llmClient.IsEnabled() {
    ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
    defer cancel()
    prompt := BuildAnalysisPrompt(result, snap, style)
    if summary, err := llmClient.GeneratePokerSummary(ctx, prompt); err == nil {
        result.Summary = summary
        result.AIEnhanced = true  // 前端展示 "✨ AI增强" 徽章
    } else {
        result.Summary = generateSummary(result, snap, style)  // 降级本地
    }
} else {
    result.Summary = generateSummary(result, snap, style)  // 纯本地模式
}
```

#### 配置方式（12-Factor App）
```bash
# 使用 OpenAI
export LLM_API_KEY="sk-xxx"
export LLM_MODEL="gpt-4o-mini"

# 使用 DeepSeek
export LLM_API_KEY="sk-xxx"
export LLM_BASE_URL="https://api.deepseek.com/v1"
export LLM_MODEL="deepseek-chat"

# 使用本地 Ollama（免费）
export LLM_API_KEY="dummy"
export LLM_BASE_URL="http://localhost:11434/v1"
export LLM_MODEL="qwen2.5"
```

#### 前端增强
- 分析结果新增 `aiEnhanced` 字段
- 当 LLM 生成摘要时，在建议旁显示 `✨ AI增强` 紫色渐变徽章
- 徽章带有柔和脉冲发光动画

### 面试要点
- **混合 AI 架构设计**：这不是"全用 LLM"或"全用规则引擎"，而是精确识别哪些环节适合本地算法（数值计算、概率模拟），哪些适合 LLM（自然语言生成、个性化表达），在正确的层级引入 AI 能力
- **优雅降级（Graceful Degradation）**：LLM 服务不可用时系统不崩溃，自动回退到本地模板。这是生产系统的关键设计模式，体现了对可用性的理解
- **Structured Prompt Engineering**：不是直接让 LLM "分析扑克"，而是先用本地算法完成所有精确计算，再将计算结果作为结构化上下文喂给 LLM 做自然语言包装。LLM 只做它擅长的事
- **零配置向后兼容**：通过 nil-safe 设计 + 环境变量配置，不设置任何配置时系统行为完全不变。体现了对开闭原则（OCP）的实践
- **多 LLM 供应商兼容**：通过可配置的 `baseURL` 实现一套代码兼容 OpenAI、DeepSeek、Ollama 等所有 OpenAI API 兼容的服务。这是微服务中"端点抽象"的典型应用
- **可以延伸讨论**：Prompt Engineering 最佳实践、LLM 调用的成本控制策略、流式响应（SSE）vs 一次性返回的取舍、本地推理（Ollama）vs 云端推理的延迟/成本分析、AI 系统的可观测性（LLM 调用日志/耗时/降级率监控）

## 问题 18：从混合 AI 架构重构为全 LLM 推理架构

### 现象
纯本地模式的策略算法（基于阈值的操作建议、模板化的摘要文案、固定规则的 Bot 决策）给出的建议不够智能和精准，用户体验差。本地算法只能根据手牌强度百分位做简单的阈值判断（如 >70% 加注，<30% 弃牌），无法理解牌面纹理、位置优势、对手行为模式等复杂因素。

### 根因分析
原架构是"混合 AI"模式：数学计算（蒙特卡洛胜率、手牌强度）在本地完成，操作建议和自然语言摘要由本地规则引擎生成，LLM 仅作为摘要的"锦上添花"增强。问题在于：

1. **本地操作建议** (`generateAdvice()`)：基于 4 组固定阈值 × 4 种风格 = 16 种硬编码策略路径。无法考虑公共牌纹理、SPR（筹码/底池比）、对手频率偏差等高级因素
2. **本地摘要** (`generateSummary()`)：模板拼接字符串，语言生硬，无法给出有深度的分析
3. **Bot 决策** (`BotDecide()`)：纯规则引擎，5 档强度 × 随机因子，行为模式固定易被利用

### 解决方案
将整个 AI 层重构为**全 LLM 推理架构**：

- **AI 顾问**（`agent.go`）：删除 `generateAdvice()`、`generateSummary()`、`estimateOpponentRanges()` 及其所有辅助函数。保留蒙特卡洛模拟和手牌强度计算作为精确数据源，但操作建议、对手范围推断、自然语言摘要全部由 LLM 生成
- **LLM Prompt**（`llm.go`）：新增 `BuildFullAnalysisPrompt()`，构建结构化 prompt 要求 LLM 返回 JSON 格式响应（`summary` + `advice[]` + `ranges[]`），实现可解析的结构化输出
- **AI 机器人**（`bot.go`）：新增 `BotDecideLLM()` 函数，通过 LLM 推理做出决策。保留极简的 `botFallbackDecision()` 作为兜底（仅在 LLM 完全不可用时使用 5 行逻辑）
- **LLM 注入链**：`main.go` → `Hub.LLMClient` → `Room.LLMClient` → `ScheduleBotAction(llmClient)` → `BotDecideLLM()`
- **结构化 JSON 解析**：`parseLLMAnalysisResponse()` 和 `parseBotLLMResponse()` 支持容错解析（直接 JSON、代码块内 JSON、大括号提取）

关键代码（LLM Bot 决策 prompt）：
```go
prompt := fmt.Sprintf(`你是一个德州扑克AI机器人，风格是「%s」。
当前局面：手牌=%s，公共牌=%s，强度=%.0f%%，胜率=%.0f%%...
请做出最优决策。必须以纯 JSON 格式回复：
{"action": "fold/check/call/raise/allin", "amount": 金额, "reason": "原因"}`, ...)
```

### 面试要点
- **架构演进决策**：从混合架构到全 LLM 架构的权衡。保留数学计算层（蒙特卡洛是精确的）而将决策层交给 LLM，体现了"让每个模块做它最擅长的事"的设计哲学
- **结构化 LLM 输出**：通过 prompt 约束 LLM 返回 JSON 而非自由文本，实现 LLM 输出的可编程消费。结合容错 JSON 解析器处理 LLM 输出的不确定性
- **依赖注入链**：`LLMClient` 从 `main()` 逐层注入到 `Room` → `Bot`，避免全局变量，保持可测试性
- **优雅兜底 vs 优雅降级**：旧架构的降级是"完整的本地系统"，新架构的兜底是"极简 5 行决策"。哲学上从"双系统冗余"变为"单系统 + 最小安全网"

## 问题 19：胜率计算精度修复 — 平局计数 Bug 与翻牌前强度表重构

### 现象
AI 顾问给出的手牌强度百分位数据有偏差，特别是翻牌前阶段，AKo 等顶级起手牌被严重低估，而部分弱牌偏差较大。翻牌后在平局频繁的公共牌面（如多对子牌面），手牌强度也会偏离正确值。

### 根因分析

**Bug 1 — `handStrengthPercentile` 平局计数逻辑错误**：

原代码在平局时 `wins++` 且 `total++`（加上循环末尾的 `total++` 共计 +2），意图是 `1/2 = 0.5` 来表示"半赢"。但问题是 `total` 被平局膨胀后不再等于 `sampleSize`，导致所有样本的胜率都被稀释。例如 500 次采样中有 50 次平局，`total` 变为 550，即使全胜也只能得到 `450/550 = 0.818` 而非正确的 `(450+25)/500 = 0.95`。

**Bug 2 — `preflopHandStrength` 线性公式过于粗糙**：

用 `highVal*0.5 - gap*0.15 + 加成` 的线性公式估算 169 种起手牌，无法准确反映真实胜率分布。例如 AKo（德州扑克前 5% 起手牌）公式算出约 0.49，严重低估；22（实际约 39% 百分位）被给了 0.50，高估。

### 解决方案

**修复 1**：改用浮点数累加，`score += 1.0`（赢）、`score += 0.5`（平局）、`score += 0`（输），最终 `score / sampleSize`，保证分母恒为采样次数。

**修复 2**：用基于百万次蒙特卡洛模拟的 169 种起手牌查表法替换线性公式（`preflopStrengthTable`），参考 Sklansky 分组 + PokerStove 胜率数据。

### 面试要点
- **浮点精度 vs 整数技巧**：原代码用整数 "1赢/2总" 的技巧模拟 0.5，虽然单次结果碰巧对，但污染了全局 `total` 计数器。这是典型的"看起来对但有副作用"的 bug
- **查表法 vs 计算法**：翻牌前起手牌只有 169 种，查表法 O(1) 且精确，优于任何线性/多项式拟合
- **数据驱动的工程决策**：用大量模拟得到的经验数据替代人工设计的公式，是扑克 AI 领域的标准做法

## 问题 20：WebSocket 重连时 send on closed channel 导致服务崩溃 + 全员弃牌时筹码蒸发

### 现象
1. 玩家频繁断连重连时，服务发生 `panic: send on closed channel`，直接崩溃重启
2. 两名玩家先后离线弃牌，底池 30 筹码（10+20两个边池）"蒸发"，筹码守恒校验报错

### 根因分析

**崩溃问题 — `send on closed channel`**：

重连流程中的竞态条件：
1. 玩家 lucas 重连 → `handleJoinRoom` 创建新 `WSConn`，新的 `SendFunc` 闭包捕获新连接
2. 但此时 `Room.Clients` 中 lucas 的旧 `Client.SendFunc` 仍指向**旧 WSConn 的 send 方法**
3. 旧 WSConn 的 `disconnect()` 被调用 → `close(sendChan)`
4. 随后另一个玩家离线触发 `LeaveRoom` → `broadcastToAll` → 遍历 `Clients` → 调用旧 lucas 的 `SendFunc` → **向已关闭的 channel 发送** → panic

根本原因：Go 中 `close(chan)` 后再 `chan <- data` 必定 panic，且 `select` 的 `default` 分支无法拦截此 panic。

**筹码丢失问题 — 全员弃牌**：

`resolveWinner()` 只处理了 `activePlayers == 1`（一人赢）和 `activePlayers >= 2`（比牌），**没有处理 `activePlayers == 0`** 的极端场景。
当两名玩家先后离线被自动弃牌时，`buildSidePots` 构建的边池 `PlayerIDs`（只含未弃牌者）为空 → 结算时 `len(eligibleResults) == 0` → `continue` 跳过 → 筹码消失。

### 解决方案

**修复 1 — 彻底杜绝 send on closed channel**：
- 给 `WSConn` 增加 `closed bool` + `closeMu sync.Mutex` 字段
- `send()` 方法先检查 `closed` 标志，已关闭则静默丢弃
- 提取 `closeSendChan()` 方法，用 mutex 保证只关闭一次
- 重连时主动调用 `oldConn.closeSendChan()` 确保旧连接不再发送

**修复 2 — 处理全员弃牌的边池结算**：
- `resolveWinner()` 增加 `activePlayers == 0` 分支：底池退还给最后弃牌的玩家（`LastActorID`），找不到则退给下注最多者
- 边池结算中 `eligibleResults == 0` 时，将该池金额分配给所有 `activePlayers` 而非直接跳过

### 面试要点
- **Go channel 安全模式**：`close(chan)` 后 send 必 panic，这是 Go 并发中最常见的陷阱之一。解决方案有 `sync.Once`、`atomic` 标志位、`select+done channel` 等，本项目选择 mutex+bool 方案兼顾简洁与可读性
- **竞态条件的系统性分析**：重连流程涉及 3 个 goroutine（新连接的 readPump、旧连接的 disconnect、broadcastToAll），需要画出时序图才能定位问题
- **防御性编程**：即使"不应该发生"的情况（所有人弃牌），也要有兜底逻辑。筹码守恒是金融系统级别的不变量，绝不能靠假设保证
