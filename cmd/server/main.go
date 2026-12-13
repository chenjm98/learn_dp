package main

import (
	"context"
	"dp/internal/game"
	"dp/internal/room"
	"dp/internal/state"
	"dp/internal/ws"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	port := "8080"
	if p := os.Getenv("PORT"); p != "" {
		port = p
	}

	// 获取可执行文件所在目录（开发时为项目根目录）
	baseDir := "."
	if exe, err := os.Executable(); err == nil {
		baseDir = filepath.Dir(exe)
	}
	// 优先使用工作目录
	if wd, err := os.Getwd(); err == nil {
		baseDir = wd
	}

	// 初始化状态管理器
	stateFile := filepath.Join(baseDir, "data", "state.json")
	stateManager := state.NewStateManager(stateFile)

	// 初始化房间管理器
	roomManager := room.NewRoomManager()

	// 尝试从状态文件恢复
	if err := stateManager.LoadState(roomManager); err != nil {
		log.Printf("未找到可恢复的状态或恢复失败: %v（正常初始化）", err)
	} else {
		log.Printf("✅ 成功从状态文件恢复游戏状态！")
	}

	// 初始化 LLM 客户端（优先从配置文件读取，环境变量可覆盖）
	var llmClient *game.LLMClient
	llmCfg := loadLLMConfig(baseDir)
	// 环境变量覆盖配置文件
	if envKey := os.Getenv("LLM_API_KEY"); envKey != "" {
		llmCfg.APIKey = envKey
	}
	if envURL := os.Getenv("LLM_BASE_URL"); envURL != "" {
		llmCfg.BaseURL = envURL
	}
	if envModel := os.Getenv("LLM_MODEL"); envModel != "" {
		llmCfg.Model = envModel
	}
	if llmCfg.APIKey != "" {
		if llmCfg.BaseURL == "" {
			llmCfg.BaseURL = "https://api.openai.com/v1"
		}
		if llmCfg.Model == "" {
			llmCfg.Model = "gpt-4o-mini"
		}
		llmClient = game.NewLLMClient(llmCfg.APIKey, llmCfg.BaseURL, llmCfg.Model)
		log.Printf("🤖 AI 模式已启用 (模型: %s, 端点: %s)", llmCfg.Model, llmCfg.BaseURL)
	} else {
		log.Println("⚠️  未配置 LLM API Key，AI 分析和 Bot 决策功能不可用")
	}

	hub := ws.NewHub(roomManager)
	hub.LLMClient = llmClient

	// 给所有已恢复的房间注入 LLMClient
	roomManager.ForEachRoom(func(r *room.Room) {
		r.LLMClient = llmClient
	})

	// 设置状态变更回调：每次广播游戏状态时，异步保存到文件
	hub.OnStateChange = func() {
		stateManager.SaveStateDebounced(roomManager)
	}

	// 模板
	tmplDir := filepath.Join(baseDir, "templates")
	tmpl := template.Must(template.ParseGlob(filepath.Join(tmplDir, "*.html")))

	// 路由
	mux := http.NewServeMux()

	// 静态文件
	staticDir := filepath.Join(baseDir, "static")
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir(staticDir))))

	// 页面路由
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if err := tmpl.ExecuteTemplate(w, "index.html", nil); err != nil {
			log.Printf("模板渲染错误: %v", err)
			http.Error(w, "内部错误", 500)
		}
	})

	mux.HandleFunc("/game", func(w http.ResponseWriter, r *http.Request) {
		if err := tmpl.ExecuteTemplate(w, "game.html", nil); err != nil {
			log.Printf("模板渲染错误: %v", err)
			http.Error(w, "内部错误", 500)
		}
	})

	// 健康检查端点（systemd / 监控用）
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})

	// WebSocket
	mux.HandleFunc("/ws", hub.HandleWebSocket)

	// API
	mux.HandleFunc("/api/rooms", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		rooms := roomManager.ListRooms()
		data, _ := json.Marshal(rooms)
		w.Write(data)
	})

	fmt.Println("===========================================")
	fmt.Println("  🃏  德州扑克 - Texas Hold'em Poker")
	fmt.Println("===========================================")
	fmt.Printf("  🌐  http://localhost:%s\n", port)
	fmt.Println("  📋  分享房间链接给你的朋友们！")
	fmt.Println("  🎙️  支持实时语音通话（WebRTC）")
	fmt.Println("  💾  支持牌局状态持久化（崩溃重启不丢数据）")
	if llmClient != nil {
		fmt.Println("  🤖  AI 分析 + Bot 决策已启用 LLM 推理")
	} else {
		fmt.Println("  ⚠️  未配置 LLM，AI 分析不可用")
	}
	fmt.Println("===========================================")

	// 使用 http.Server 支持优雅关闭
	// 注意：不设置 WriteTimeout，因为 WebSocket 长连接需要持续写入
	server := &http.Server{
		Addr:        ":" + port,
		Handler:     mux,
		ReadTimeout: 15 * time.Second,
		IdleTimeout: 120 * time.Second,
	}

	// 优雅关闭：监听系统信号
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		sig := <-sigCh
		log.Printf("收到信号 %v，开始优雅关闭...", sig)

		// 关闭前先取消 debounce 定时器（防止竞态）
		stateManager.CancelDebounce()

		// 立即保存最终状态
		log.Println("💾 正在保存游戏状态...")
		if err := stateManager.SaveState(roomManager); err != nil {
			log.Printf("保存状态失败: %v", err)
		} else {
			log.Println("✅ 游戏状态已保存")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := server.Shutdown(ctx); err != nil {
			log.Printf("优雅关闭失败: %v", err)
		}
		log.Println("服务已关闭")
	}()

	log.Printf("服务启动，监听端口 %s (PID: %d)", port, os.Getpid())
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal("服务器启动失败:", err)
	}
}

// llmConfig 配置文件中的 LLM 配置
type llmConfig struct {
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
}

// configFile 配置文件结构
type configFile struct {
	LLM llmConfig `json:"llm"`
}

// loadLLMConfig 从 config.json 读取 LLM 配置
func loadLLMConfig(baseDir string) llmConfig {
	cfgPath := filepath.Join(baseDir, "config.json")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		// 配置文件不存在，返回空配置（后续由环境变量填充）
		return llmConfig{}
	}
	var cfg configFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		log.Printf("⚠️  解析配置文件 %s 失败: %v（将使用环境变量）", cfgPath, err)
		return llmConfig{}
	}
	log.Printf("📄 已从 config.json 加载 LLM 配置")
	return cfg.LLM
}
