# ============ 构建阶段 ============
FROM golang:1.24-alpine AS builder

WORKDIR /app

# 先复制依赖文件，利用 Docker 缓存
COPY go.mod go.sum ./
RUN go mod download

# 复制源码并编译
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o poker-server ./cmd/server/

# ============ 运行阶段 ============
FROM alpine:3.19

RUN apk --no-cache add ca-certificates tzdata
ENV TZ=Asia/Shanghai

WORKDIR /app

# 从构建阶段复制二进制文件和静态资源
COPY --from=builder /app/poker-server .
COPY --from=builder /app/templates ./templates
COPY --from=builder /app/static ./static
# 复制 LLM 配置文件（如存在）
COPY --from=builder /app/config.json ./config.json

EXPOSE 8080

CMD ["./poker-server"]
