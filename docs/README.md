# 德州扑克项目 - 技术文档

这是一个基于 Go + WebSocket + WebRTC 的实时多人德州扑克网页游戏。本目录记录了开发过程中遇到的技术难点、解决方案以及架构设计思考。

## 📌 项目亮点

- Go 后端 + 原生前端，无框架依赖，轻量高性能
- WebSocket 实现实时游戏状态同步
- WebRTC P2P 实现低延迟语音通话
- Web Audio API 合成全部音效，零音频文件依赖
- 完整的重连机制，支持刷新页面不丢失游戏状态
- 牌桌前端按“背景 / 牌桌 / 状态通知 / 控制区”四层重构，少人数布局更稳定

## 📂 文档目录

| 文档 | 内容 |
|------|------|
| [problems-and-solutions.md](./problems-and-solutions.md) | 开发中遇到的所有技术问题及解决方案（面试重点） |
| [architecture.md](./architecture.md) | 项目架构设计与技术选型 |

## 🛠 技术栈

- **后端**: Go, gorilla/websocket, google/uuid
- **前端**: 原生 HTML/CSS/JS, WebRTC (P2P 语音), Web Audio API
- **通信**: WebSocket (游戏状态同步), WebRTC (语音通话)
