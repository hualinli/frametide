# FrameTide · 帧潮

已实现账号与会话管理、[资料编辑、公开主页和关注关系](docs/relationships.md)、[视频直传](docs/uploads.md)、[封面、发布、作品管理与游客播放](docs/publication.md)、[点赞、收藏夹与统计](docs/m5.md)、[关注流与通用事件投递](docs/m6.md)、[沉浸式播放和 Fast Start](docs/m7.md)、[播放统计与观看历史](docs/m8.md)、[评论与回复](docs/m9.md)。后端使用 [Hertz v0.10.6](https://github.com/cloudwego/hertz/releases/tag/v0.10.6)、GORM、PostgreSQL 和 Redis。其他模块的进度与设计见[设计文档](docs/README.md)。

## 本地启动

准备 Go 1.27.3、Docker Compose v2 或更新版本、Make、OpenSSL 和 tar。执行 curl 验收脚本还需要 Bash、curl 和 jq。

```sh
make dev
```

首次启动会生成权限为 600 的本地 `.env`，启动 PostgreSQL、Redis、Kafka 和 RustFS，使用 golang-migrate 应用 [SQL 迁移](db/migrations)，创建媒体任务、首次公开发布、评论删除及观看行为主题并准备 FFprobe 和 FFmpeg 镜像。脚本同时启动 Hertz、`media-worker`、视频与评论两个 `interaction-worker`、`relay`、`comment-cleaner`、`feed-worker` 和 `watch-worker` 八个进程。API 和媒体 Worker 的雪花节点默认分别是 0 和 1，部署多实例时分别配置独立的 FT_NODE_ID 和 FT_WORKER_NODE_ID。默认只监听本机。API 地址为 `http://127.0.0.1:8080`，PostgreSQL 和 Redis 的宿主端口分别为 `15432` 和 `16379`。数据卷保留时也要保留对应的 `.env`。

### 打开前端

后端运行后，在项目根目录另开终端。前端采用 React 19.3.1、Vite 8.4.2 和 TypeScript。需要 Node.js 20.19+ 或 22.12+ 和 npm。

```sh
cd web
npm ci
npm run dev
```

访问 [http://127.0.0.1:5173](http://127.0.0.1:5173)。页面支持注册后自动登录、登录、查看和复制用户 ID、修改用户名、退出登录。登录凭证存于当前标签页的 `sessionStorage`，刷新会向后端重新确认会话有效性。勾选“记住用户名”只持久保存用户名。

开发和本地预览时，Vite 将 `/api` 转发给本机 8080 端口。若后端在 8090，改用 `FT_API_URL=http://127.0.0.1:8090 npm run dev`。执行 `npm run build` 做类型检查和构建，部署 `web/dist` 时需为 `/api` 配置同源反向代理。

登录后进入创作中心，选择 MP4 上传，校验成功后点击「编辑发布」。默认私密，选「公开」后发布即可在发现页看到卡片。进入「我的作品」管理草稿和发布记录。点击右上角头像进入账号管理。默认允许的上传来源为 `http://127.0.0.1:5173`。浏览器请使用页面给出的 127.0.0.1 地址。

如果 8080 已被占用，在项目根目录执行 `FT_ADDR=127.0.0.1:18080 make dev`，再在 web 目录执行 `FT_API_URL=http://127.0.0.1:18080 npm run dev`。其他容器端口和联调方法见[上传说明](docs/uploads.md)。

### 短视频播放

根路径和 [短视频](http://127.0.0.1:5173/#shorts) 提供沉浸式最新与关注流，右上角网格图标进入[卡片列表](http://127.0.0.1:5173/#home)。上下滑动或用方向键切换，空格暂停或恢复，M 切换声音。双击点赞，长按临时两倍速。用户切到其他页面时暂停。点「最新」浏览按首次公开时间排序的作品，尚未接入个性化排序。

开发机只需能运行 Docker。媒体探测、Fast Start 和自动截帧均使用项目固定镜像，无需在宿主机安装 ffmpeg 或 ffprobe。M7 不新增数据库迁移，已有作品不自动重封装。详见 [M7 决策与实验](docs/m7.md)。

### 评论与回复

从同步评论版升级时，先停止旧 API、Relay 和互动 Worker，再执行 `make dev` 应用至 000010_like_targets，前端也要同步更新。详见[升级和回滚](docs/async-comment-likes.md#升级和回滚)。短视频侧边、公开作品卡片和详情页都提供评论入口。游客可查看最新、热门与楼内回复；登录后可以发表、回复、点赞或删除自己的评论。作品作者可移除本作品的评论。详见 [M9 设计](docs/m9.md) 和 [API](docs/api.md#m9-评论与回复)。

### 播放统计与观看历史

从 M7 升级时停止旧进程，使用 `make dev` 应用 000008 并准备 Kafka 主题。首次上线从零开始记录，不回填既往播放量。登录后打开卡片页的「我的记录 → 观看历史」查看最近播放的位置，点击作品可续播。在「我的作品」中进入已发布作品的管理页，查看近 60 分钟播放分析。

默认开发启动流程会启动播放统计 Worker，独立调试使用 `make watch-up` 和 `make watch-worker`。详见 [M8 口径与故障边界](docs/m8.md)、[批量重放实验](experiments/m8/README.md)和[接口](docs/api.md#m8-播放行为与历史)。

### 主页与关注

登录后从「首页 → 我的主页」编辑昵称、简介和头像。点击作品作者访问主页，关注和粉丝列表对游客公开。使用不同浏览器或独立窗口验证回关与互关。已有环境需要先执行 `make migrate`，重新启动 API。M4 引入 000005_social，不修改已有账号。

`FT_FOLLOW_LIMIT` 默认 5000，`FT_FOLLOW_CACHE=false` 可切换到数据库批查。运行 `node scripts/smoke-social.mjs` 验证关系与资料接口，脚本会在开发环境创建三个账号。详见[测试和计数基线](docs/relationships.md)。

### 点赞与收藏

登录后从发现页或详情页点赞、选择多个收藏夹。通过 [我的点赞](http://127.0.0.1:5173/#library/likes) 和 [全部收藏](http://127.0.0.1:5173/#library/favorites) 管理私人列表。主页获赞包含未删除的私密作品。

从 M4 升级请先停止旧版写入进程，用 `make dev` 应用 000006 迁移并启动开发服务。迁移会锁定关注与作品表以回填历史计数。原 redis 保留数据卷，承担 State 角色，新增 redis-cache 对应宿主 16380。独立部署请分别设置 FT_REDIS_URL、FT_REDIS_CACHE_URL。每类点赞启动一个 Worker，分别使用 `make interaction-worker` 和 `make comment-like-worker`。详见 [M5 运行与对账](docs/m5.md) 和 [API](docs/api.md#m5-互动接口)。

### 关注流

登录后点击发现页的「关注」，或打开[关注动态](http://127.0.0.1:5173/#feed)。关注作者后可查看其历史公开作品；自己的投稿只出现在最新发布和作品管理。M5 升级时先停旧写入进程，执行 `make dev` 应用 000007 迁移。历史作品通过回源可见，不补发旧事件。小账号默认纯拉，验证推送见 [M6 配置和验收](docs/m6.md)。

### 查看监控

运行 API 后另开一个终端执行 `make monitor`，访问 [Grafana 运行概览](http://127.0.0.1:3000/)。本地面板已预置，无需导入。执行 `make monitor-down` 仅停止监控。指标含义、端口、鉴权中间件与可选 pprof 见[监控说明](docs/monitoring.md)。

### 本地 Kafka

执行 `make kafka` 启动单节点 KRaft。宿主机的 Go 客户端连接 `127.0.0.1:9092`，同一 Compose 网络的容器连接 `kafka:29092`。明文单副本仅供本地开发。`make dev` 会调用 `make media-up`，其中已包含 Kafka。

执行 `make kafka-smoke` 创建专用测试主题，以 franz-go 写入 100 条 JSON，收到确认后启动消费者，分批核对顺序和内容。重复执行可复用该主题。执行 `make kafka-down` 单独停止 Kafka，保留数据卷。

媒体校验和资源回收使用 Kafka 通知与状态补偿。首次公开的作品在同一事务写入 Outbox，Relay 转交 Kafka，Feed Worker 分发给活跃收件箱。见[事件写入策略与 WAL 对照实验](docs/events.md)。

### 后端验证

在项目根目录执行以下命令。

```sh
make smoke
make test
make test-redis
```

[验收脚本](scripts/smoke-auth.sh)使用随机名字执行真实 HTTP 请求，每轮在目标服务创建三个测试用户。另可执行 `node scripts/smoke-media.mjs /path/to/valid.mp4` 验证直传、封面、发布、可见性和删除。该脚本在目标服务注册三个账号，测试作品在流程结束前软删除。只对开发环境运行。结束时在第一个终端按 Ctrl+C，再执行 `make down` 停止依赖，保留数据卷。

| 入口 | 用途 |
| --- | --- |
| `make migrate` | 启动本地依赖并向前迁移，可重复执行 |
| `make media-up` | 准备 RustFS、Kafka 主题和 ffprobe 镜像 |
| `make run` / `make worker` | 依赖、数据库和迁移就绪后，分别启动 API / 媒体 Worker |
| `FT_ADDR=127.0.0.1:8090 make dev` | 自定义 API 地址，验收时配合 `BASE_URL=http://127.0.0.1:8090 make smoke` |
| `go run ./cmd/api` | 已配置外部数据库、Redis 和[对象存储参数](docs/uploads.md)时启动。需提前对目标数据库执行迁移，`make migrate` 仅面向本地 Compose |

## HTTP 接口

普通接口返回 `code`、`message`、`data`。成功时 `code` 为 0，业务字段放在 `data` 里。详见[响应及错误码](docs/api.md)。

请求体使用 `application/json`。用户名可修改，支持 1–32 个 Unicode 字母、数字或下划线。会去除首尾空白并作 NFC 规范化，按数据库 `lower(username)` 判重和登录，保留展示大小写。密码为 8–128 个字符，不能全是空白，保留原始输入。

| 方法和路径 | 输入 | 成功 |
| --- | --- | --- |
| `POST /api/v1/auth/register` | `username`、`password` | 201，返回 `data.user`，需要另行登录 |
| `POST /api/v1/auth/login` | `username`、`password` | 200，返回 `data.user`、`data.token` 和 `data.token_type` |
| `GET /api/v1/users/me` | Bearer 凭证 | 200，返回 `data.user` |
| `PATCH /api/v1/users/me/username` | Bearer 凭证和新 `username` | 200，`data.user` 返回相同 ID 和新用户名 |
| `POST /api/v1/auth/logout` | Bearer 凭证 | 200，`data` 为 null，重复撤销不报错 |

`user` 只包含 `id` 和 `username`。雪花 ID 在 PostgreSQL 中用 `BIGINT`，HTTP 响应用十进制字符串。改名后原有会话不变，之后用新名字登录，旧名字可再次注册。

### 手动验证

以下命令用于本地演示。使用临时密码，登录响应中的令牌只保存在当前 shell 变量里。

```sh
api=http://127.0.0.1:8080/api/v1
name="帧潮_$(openssl rand -hex 4)"
password="$(openssl rand -hex 16)"
payload=$(printf '{"username":"%s","password":"%s"}' "$name" "$password")
printf '%s' "$payload" | curl -fsS --json @- "$api/auth/register" | jq .
token=$(printf '%s' "$payload" | curl -fsS --json @- "$api/auth/login" | jq -er .data.token)
printf 'Authorization: Bearer %s\n' "$token" | curl -fsS -H @- "$api/users/me" | jq .
printf 'Authorization: Bearer %s\n' "$token" | curl -fsS -H @- -X PATCH \
  --json "{\"username\":\"${name}_new\"}" "$api/users/me/username" | jq .
printf 'Authorization: Bearer %s\n' "$token" | curl -si -H @- -X POST "$api/auth/logout"
unset token payload password
```

重名时返回 HTTP 409 和 `{"code":11003,"message":"这个用户名已被使用，请换一个。","data":null}`。密码错误和会话过期均使用 HTTP 401，业务码分别为 `11005` 和 `11006`。前端只在收到 `11006` 时将会话视为失效。

## 设计与限制

- [认证取舍](docs/auth.md)中选定 Redis Session。登录签发 32 字节随机凭证，Redis 只用摘要定位会话，身份关联雪花 ID。当前默认空闲 7 天、最长 30 天。撤销与续期互斥，其他登录会话不受影响。
- [用户模块](internal/user/service.go)使用 Argon2id 和独立随机盐。每次哈希用 19 MiB 内存、两次迭代、一个并行通道，开发环境限制每个进程同时执行四次哈希。该上限用于保护资源，公开部署前还要做登录限流和 TLS。
- [雪花 ID](internal/platform/snowflake/snowflake.go)使用 2026-01-01 UTC 纪元，41 位毫秒、10 位节点和 12 位序号。`FT_NODE_ID` 默认为 0，多实例需分配不同的 0–1023 节点号。进程内检测到时间回拨会拒绝发号。
- 暂用这里的接口说明和可执行 curl 脚本维护调用约定。前端开始依赖生成客户端或多人并行修改契约时再引入 OpenAPI 和 Swagger UI。

M10 已启用[限流与过载保护](docs/protection.md)。先更新两个点赞 Worker，再切换 API。新增点赞事件要求对应分区存在新鲜反馈。

[M10.2 异步可靠性](docs/m102.md) 使用 000011 迁移。旧版本升级前请查看进程切换顺序和人工重放说明。
