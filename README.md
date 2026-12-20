# SES_Docker_Demo

基于 Docker Compose / Swarm 的极简高可用 SES 邮件服务：4 个容器（`frontend` / `backend` / `db` / `mq`）、PostgreSQL 16 四表、NATS JetStream 消息队列。

架构、Schema 与全部 17 个 HTTP 接口契约已锁定在 [SES_Architecture_and_API_Spec_v1.0.pdf](SES_Architecture_and_API_Spec_v1.0.pdf)（`v1.0.0-FROZEN`）。

## 目录分工

- `backend/`：Go + Gin HTTP API、NATS JetStream 消费者与内置 SMTP 客户端（含 `backend/Dockerfile`）
- `frontend/`：Nginx + 静态页面（管理台 `index.html` 与公开订阅页 `subscribe.html`，含 `frontend/Dockerfile`）
- `docker-compose.yml` / `docker-stack.yml` / `.env.example`：编排配置（`db` 使用官方 `postgres:16-alpine`，`mq` 使用官方 `nats:2-alpine`）

## CI/CD 自动构建镜像

仓库已配置 [`.github/workflows/docker-build.yml`](.github/workflows/docker-build.yml)：

- 当 `backend/Dockerfile` 或 `frontend/Dockerfile` 存在时，推送到 `main` 或打 `v*` 标签会自动使用 Docker Buildx 构建并推送到 **GHCR**（无需额外配置 Secret，直接使用 `GITHUB_TOKEN`）：
  - `ghcr.io/chyuqi/ses-backend`
  - `ghcr.io/chyuqi/ses-frontend`
- Pull Request 阶段仅执行构建校验，不推送镜像。
- 对应目录的 `Dockerfile` 尚未提交时，任务会友好跳过并输出提示，避免误报失败。
