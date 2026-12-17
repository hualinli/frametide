# 本地监控与请求鉴权

[返回设计目录](README.md) · [会话设计](auth.md)

## 跑起来

在仓库根目录启动 `make dev`，另开一个终端执行 `make monitor`。已运行新版 API 时只需第二步。监控容器独立于 PostgreSQL 和 Redis，不需要安装前端依赖。

| 入口 | 用途 |
| --- | --- |
| [Grafana](http://127.0.0.1:3000/) | 直接进入 FrameTide 面板，本地匿名访问者只有 Viewer 权限 |
| [Prometheus Targets](http://127.0.0.1:9090/targets) | 检查 `frametide-api` 的抓取结果，默认每 5 秒一次 |
| [原始指标](http://127.0.0.1:9091/metrics) | 只提供 Prometheus 指标。业务端口 8080 不提供此路由 |
| [pprof](http://127.0.0.1:6060/debug/pprof/) | 默认关闭。需要时用 `FT_PPROF=1 make run` 启动 API，诊断后重启恢复默认 |

默认针对本机 macOS Docker 环境。Prometheus 容器通过 `host.docker.internal:9091` 访问宿主机。若改用其他网络或设置 `FT_METRICS_ADDR`，同步调整 [prometheus.yml](../deploy/monitoring/prometheus.yml) 的目标并重启 Prometheus。调试、指标、Grafana 和 Prometheus 都只应由可信环境访问。不要把本地匿名访问配置直接搬到公网。

执行 `make monitor-down` 只停止监控容器，`make down` 一并停止数据库与 Redis。两者都保留命名卷。面板源文件在 [api.json](../deploy/monitoring/dashboards/api.json)。

## 为什么自己写一层 Hertz 中间件

[CloudWeGo 文档推荐的扩展](https://www.cloudwego.io/docs/hertz/tutorials/third-party/prometheus/) 用 `server.WithTracer` 接入。它按方法、路由模板、状态码记录请求量和微秒耗时，支持[自定义桶、注册表和 Go 采集器](https://github.com/hertz-contrib/monitor-prometheus/blob/main/options.go)。如果只关心 HTTP 吞吐与延迟，直接使用它会更省事。

FrameTide 采用 [Prometheus Go 客户端](https://pkg.go.dev/github.com/prometheus/client_golang/prometheus)负责注册、直方图、运行时和抓取协议，自己维护 HTTP 和鉴权两个观测点。HTTP 计数按状态码拆分，延迟桶仅按方法与路由拆分，控制序列数量。鉴权耗时单独计量，无需把登录时的 Argon2id 计算混入会话查询。代价是我们要维护中间件顺序、异常处理、分桶和测试。没有同时启用另一套 HTTP 计数。

### 一次请求经过哪些阶段

1. [RequestID](../internal/httpapi/middleware/request_id.go) 为进入中间件链的每个请求生成 UUID v4。客户端可从响应头 `X-Request-ID` 读取，服务端通过 `middleware.GetRequestID(ctx)` 取得。公网入口忽略客户端自带的 ID，同一次业务操作的重试会得到新 ID。
2. [AccessLog](../internal/httpapi/middleware/access_log.go) 和 [ObserveHTTP](../internal/httpapi/middleware/metrics.go) 分别记录访问日志和指标。两者在内层返回后读取最终状态码，包括鉴权拒绝和恢复后的 500。HTTP 指标的耗时不含访问日志输出、网络传输和前置协议解析。
3. [Recovery](../internal/httpapi/middleware/recovery.go) 沿用 Hertz 的异常捕获，在回调中记录请求 ID、异常类型和堆栈。对于当前的非流式 API，若处理函数 panic，会清空尚未发送的响应并返回 HTTP 500 和 `{"code":10000,"message":"服务器内部错误，请稍后重试。","data":null}`。
4. [Timeout](../internal/httpapi/middleware/timeout.go) 为 v1 接口设置 5 秒的 context 截止时间。下游查询必须传递并响应这个 context，耗时计算不会被强制终止。
5. [RequireSession](../internal/httpapi/middleware/auth.go) 只在受保护组执行。读取凭证、调用一次 Resolve，成功后由 `middleware.UserID(c)` 取回精确的 int64。会话无效返回 401，依赖异常返回 503，两者都终止调用。业务权限由业务模块继续判断。

注册和登录是公开入口。登出直接按凭证幂等撤销，避免先续期再删除。三者都统计 HTTP 指标，不计入受保护路由的会话校验次数。

### 如何定位一次失败请求

即使只有一个 API 进程，也会同时处理多次同路径的请求。用 `curl -i http://127.0.0.1:8080/api/v1/users/me` 或浏览器网络面板取得响应头中的 ID，在 API 日志里查找对应的 `request_id`。发生 panic 时同一个 ID 会出现在访问日志和异常日志中。它不作为登录凭证、幂等键或 Prometheus 标签。

访问日志仅包含请求 ID、方法、路由模板、状态、业务码和耗时。未知路由归为 `unmatched`。用户 ID、原始路径、查询参数、密码、令牌、SQL 和 Redis 键均不作为指标标签。

## 怎么看数据

| 看到的现象 | 接下来核对什么 |
| --- | --- |
| 401 增多 | 先按路由区分登录失败和受保护接口拒绝，再看 Session 的 `invalid`。只有 `error` 表示解析依赖异常 |
| `/users/me` 变慢 | 分别看鉴权耗时、Redis 命令耗时、PostgreSQL 连接等待与查询耗时。不同分布的 P99 不能直接相减 |
| Redis 出现未命中 | `miss` 包括不存在或过期的会话，`script_miss` 是 Lua 脚本缓存未命中，可回退到 EVAL。只把 `error` 计入命令错误 |
| 数据库报错但 HTTP 没有 5xx | pgx 记录查询返回的错误，包括可能被业务转换成 409 的唯一约束冲突。查询计时不包含 database/sql 取连接的等待 |
| 已在线但耗时图为空 | 首次请求后才产生相应序列。速率需要至少两次采样，空闲窗口没有可用分位数。累计值随 API 进程重启归零 |

### 复现与验证

在开发环境用 `make smoke` 跑注册、登录、改名和退出，会创建测试账号。想只观察鉴权拒绝，可以多次执行下面的只读请求。

```sh
curl -i http://127.0.0.1:8080/api/v1/users/me
curl -fsS http://127.0.0.1:9091/metrics | grep -E '^frametide_(http_requests_total|session_resolve_duration_seconds_count)'
```

按接口看最近 1 分钟 P99 时，先对每个桶求速率，再按路由汇总。结果单位是秒。短时间样本稀少时，直方图的估计值只能用于观察趋势。

```promql
histogram_quantile(0.99, sum by (le, method, route) (
  rate(frametide_http_request_duration_seconds_bucket{job="frametide-api"}[1m])
))
```

### 首次联调记录 · 2026-12-13

在本机使用容器内的 k6 0.57.0 访问宿主机 API。预先注册、登录一个临时账号，以固定每秒 5 次、持续 25 秒的速率请求 `GET /api/v1/users/me`，逐次校验 200 和返回的字符串 ID。注册、登录与登出不计入 k6 的这组请求。另发一次无凭证请求验证拒绝计数。

| 客户端请求数 | ID 校验通过 | 平均耗时 | P50 | P95 | P99 |
| --- | --- | --- | --- | --- | --- |
| 125 | 125 | 2.25 ms | 2.21 ms | 2.89 ms | 3.76 ms |

Grafana 数据源和原始指标均显示 125 次有效校验、1 次无效校验，与 HTTP 状态码对应。客户端耗时包含通信和查询用户信息的时间，不能当作 Redis Session 本身的耗时。该实验验证采集链路，未测容量上限。
