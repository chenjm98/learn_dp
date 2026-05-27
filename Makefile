.PHONY: run build clean

# 默认运行
run:
	cd $(shell pwd) && go run ./cmd/server/

# 编译
build:
	go build -o bin/poker-server ./cmd/server/

# 清理
clean:
	rm -rf bin/

# 开发模式运行（自动重载需要安装 air）
dev:
	@which air > /dev/null 2>&1 || (echo "安装 air: go install github.com/air-verse/air@latest" && exit 1)
	air
