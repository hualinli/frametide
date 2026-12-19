# 视频直传与私密草稿

[设计目录](README.md) · [媒体设计](media.md) · [认证与 SSE](api.md)

## 怎么试

在仓库根目录执行 `make dev`。脚本依次启动容器、迁移数据库、准备主题和探测镜像，再启动 API 和独立 Worker。另开一个终端进入 `web`，首次执行 `npm ci`，然后运行 `npm run dev`。打开 [创作中心](http://127.0.0.1:5173/)，登录后选择或拖入 MP4。在“我的上传”里可以刷新记录、重新确认已传文件、放弃未完成的上传，以及预览校验通过的私密草稿。

- 单文件上限 500,000,000 字节，时长 1–300 秒，要求 MP4、单路 H.264 视频、可选 AAC 音频。浏览器需支持相应编码。服务端会核对实际数据，文件名只用于本地提示。
- 投稿使用单文件 PUT，暂不支持断点续传和转码。[作品管理和播放](api.md#作品与播放)通过作品 ID 操作。取消上传不能删除已完成的草稿。
- 本地运行需要可访问 Docker 的主机。每次校验启动一个断网、限制 CPU 和内存的 ffprobe 容器，探测时容器内使用内存盘，需要重封装时另用隔离的磁盘卷。校验结束容器自动清理。镜像摘要见 [image.txt](../internal/platform/probe/image.txt)。这种方式优先隔离和本地复现，容器启动及完整文件传输都有成本。

## 开发机是否要安装 FFmpeg

无需在宿主机安装 ffmpeg 或 ffprobe。当前 [探测和截帧实现](../internal/platform/probe/probe.go) 调用 Docker 内的二进制。`make dev` 通过 `media-up` 检查并按需拉取[固定镜像](../internal/platform/probe/image.txt)。已有镜像时直接复用。生产若沿用同一实现，运行媒体 Worker 的节点也需要 Docker 和该镜像，仅安装系统二进制不会改变调用方式。

## 调用顺序

以下路由都在 `/api/v1/media` 下，需要用户 Bearer 凭证。ID 一律使用十进制字符串。普通响应读取 `data`。未授权访问其他用户的素材返回 404。

| 方法与路径 | 请求与响应 |
| --- | --- |
| POST `/uploads` | 提交 `{"request_id":"随机 UUID","size":123456}`。同一账号重试使用原 UUID 和大小。返回 asset、upload_url、headers 和 expires_at，非待上传状态只返回 asset |
| PUT 到 upload_url | 直接发文件字节和返回的 headers，不使用表单，不附带 FrameTide 令牌。浏览器根据 File 设置 Content-Length。签名覆盖声明长度和 `If-None-Match: *` |
| POST `/:id/confirm` | HEAD 成功后登记异步任务，校验中返回 202。重复确认已完成的素材会返回已有结果 |
| GET `/:id/events` | fetch 携带 Authorization 与 Accept: text/event-stream。首帧为当前快照，后续 media 事件的 data 是素材对象，id 为状态代次 |
| GET `/:id` | 查询本人素材状态。ready 时包含 video_id、宽高和毫秒时长 |
| GET `/uploads?before=上一页末条ID` | 按素材 ID 倒序，省略 before 从最新开始。每页 20 条，返回 items 与 has_more |
| GET `/:id/preview` | 重新核对作者、草稿、可见性和当前源引用。返回有效期 60 秒的私有 GET 地址，支持 Range |
| DELETE `/:id` | 放弃待上传、校验中或失败的素材。已取消时幂等成功。已生成草稿返回 409 |

错误码 12001 表示非法申请，12002 表示状态冲突，12003 表示上传凭证过期，12004 表示文件尚未传入，12005 表示上传或草稿名额已满。签名 PUT 地址可以使用约 30 分钟，过期后重新申请新键。若上传响应丢失，条件重试收到 412 时仍要调用确认接口。不要将签名 URL 输出到日志。

## 谁负责推进状态

1. [上传服务](../internal/upload/service.go) 在同一账号的短事务内检查幂等键。确认时先检查归属，在事务外执行 HEAD，再锁素材并按旧 revision 写入。事务提交后尝试发送 Kafka，消息只含媒体 ID、动作与代次。
2. [Worker](../internal/upload/worker.go) 按代次领取六分钟租约。外部下载、探测、重封装、截帧和上传共用 5 分钟预算，不持有数据库事务。写回前重新核对代次和租约。新源绑定、旧对象回收登记、有效文件的 ready 更新、首次封面绑定（成功时）和草稿插入在同一事务内，任一步失败都回滚。格式错误记录失败原因，不产生草稿。
3. 每 5 秒扫描一批到期行，最多 50 条，首个补偿期限 30 秒。领取中断后等待租约到期，重试退避有上限。待确认文件 24 小时后过期。失败、过期和取消的文件最早在 PUT 凭证失效加 1 分钟后才能删除，删除前再检查是否仍有作品引用。超长在途上传仍有迟到写入风险，存储侧定期全量对账尚未实现。
4. Redis Pub/Sub 只通知 API 重新读取 PostgreSQL。流开始前先查归属，订阅后重新读取，避免错过状态变化。每条连接最长 8 秒，客户端在非终态重新鉴权连接，最多同时跟踪三条。直传百分比来自浏览器，SSE 传校验状态。已建立的流在下次连接时重新校验会话。

## 配置与验证

| 变量 | 默认值与说明 |
| --- | --- |
| FT_ADDR / FT_API_URL | API 默认 `127.0.0.1:8080`。前端默认转发到 `http://127.0.0.1:8080`，端口变更时两边一起调整 |
| FT_WEB_ORIGIN | RustFS 允许的浏览器来源，默认 `http://127.0.0.1:5173`。修改后重新执行 make media-up |
| FT_S3_ENDPOINT / FT_S3_BUCKET | 默认 `http://127.0.0.1:9000` 和 `frametide`。API 与浏览器均须能直接访问签名里的地址 |
| FT_S3_ACCESS_KEY / FT_S3_SECRET_KEY | 本地 Compose 使用 frametide-local 和 .env 中的开发密码。外部存储请配置独立凭证和私有桶 |
| FT_KAFKA_BROKERS | 默认 `127.0.0.1:9092`，多地址用逗号分隔。主题 frametide.media.jobs，消费组 frametide-media-v1 |

```sh
# 使用独立的临时 PostgreSQL 和模拟外部 I/O 验证租约、取消、补偿和建草稿回滚
FT_TEST_UPLOADS=1 go test -race -count=1 -run '^TestUploadLifecycle$' ./integration

# 仅在开发环境执行。会注册两个测试账号，并在验证发布与播放后删除测试作品
node scripts/smoke-media.mjs /path/to/valid.mp4
```

2026-12-17 的隔离联调使用 4 秒、640×360 的 H.264 样片，覆盖 Chromium 跨域 PUT、SSE、刷新恢复、真实播放、错误输入与账号隔离。Range 返回 206 且内容一致。未实测满 500 MB 的上传和持续高并发。
