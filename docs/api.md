# HTTP 响应、错误码与 SSE

[返回目录](README.md) · [认证与会话](auth.md) · [监控](monitoring.md)

## 用户模块的 JSON 契约

普通 v1 业务接口已统一使用三个字段。成功保留 2xx 状态码，`code` 为 0，`message` 为 `success`。失败保留 4xx 或 5xx 状态码，返回稳定的数字业务码、可以展示给用户的消息和 `data: null`。响应头 `X-Request-ID` 用于关联日志。

注册成功返回 HTTP 201。ID 是字符串。

```json
{"code":0,"message":"success","data":{"user":{"id":"125507128306696192","username":"帧潮"}}}
```

重复注册返回 HTTP 409。

```json
{"code":11003,"message":"这个用户名已被使用，请换一个。","data":null}
```

**迁移旧客户端**　把原先的 `user`、`token` 和 `token_type` 改为从 `data` 中读取。登出由 204 空响应改为 200 和 `{"code":0,"message":"success","data":null}`。应用层代码按业务码分支，不匹配中文提示文本。对象存储的直接响应、监控端点、SSE 事件流和代理在请求到达应用前产生的错误均有各自的协议。

| 业务码 | HTTP | 场景 |
| --- | --- | --- |
| 10000 | 500 | 未登记异常、panic。响应中不得包含原始错误和堆栈 |
| 10001 | 400 | JSON 解析失败、存在未知字段或多个请求体 |
| 10002 | 415 | 请求体缺少正确的 JSON 媒体类型 |
| 10003 | 429 | 密码哈希工作槽已满，参考 Retry-After |
| 10004 | 503 | 数据库或会话服务暂时不可用，保留本地凭证 |
| 10005 | 404 | 未找到路由或资源 |
| 10006 | 405 | 路由存在但请求方法不支持 |
| 10007 | 504 | 传到响应层的请求截止时间错误 |
| 11001 | 400 | 用户名不符合规则 |
| 11002 | 400 | 注册密码不符合规则 |
| 11003 | 409 | 注册或改名时用户名已占用 |
| 11004 | 400 | 登录缺少用户名或密码 |
| 11005 | 401 | 用户名或密码错误，统一处理不存在的账号 |
| 11006 | 401 | 会话无效或已过期，清除本标签页令牌并提示重新登录 |

[媒体上传接口](uploads.md)使用 12xxx，作品使用 13xxx，后续预留 14xxx 给互动、15xxx 给 Feed。新错误在 [apperr](../internal/apperr/error.go) 定义公开内容，在 [response](../internal/httpapi/response/response.go) 登记 HTTP 映射并补测试。包装错误的上下文仅供内部诊断，只有登记过的公开文案能进入响应。不得将请求体、原始密码、完整令牌、签名 URL、数据库错误或堆栈放进业务消息。

## 媒体进度的 SSE 方案

**已实现 fetch + Bearer + SSE。** [上传状态订阅](uploads.md)通过独立超时的 Hertz 路由接入，五个用户接口仍然是普通 JSON。

SSE 定义服务端返回的事件格式，HTTP 请求仍可携带认证信息。浏览器内置 [EventSource 构造器](https://developer.mozilla.org/en-US/docs/Web/API/EventSource/EventSource) 只提供 URL 和 withCredentials 选项，没有自定义请求头参数。[fetch](https://developer.mozilla.org/en-US/docs/Web/API/Fetch_API/Using_Fetch) 支持传入请求头，并能从响应体读取字节流。LLM 接口常以 POST 发送输入，再按 [SSE 格式](https://developers.openai.com/api/docs/guides/streaming-responses) 接收多次增量输出。

前端继续使用当前登录签发的随机 Session Token。下例中 eventsURL 对应 `/api/v1/media/{id}/events`。

```ts
const res = await fetch(eventsURL, {
  headers: { Authorization: 'Bearer ' + token, Accept: 'text/event-stream' },
  signal: controller.signal,
})
```

- 在发送响应头前检查会话和素材归属。凭证无效时返回 401 与 11006。按 [RFC 6750](https://www.rfc-editor.org/rfc/rfc6750.html#section-2.3) 的建议，避免把令牌放在容易进入访问日志的 URL 中。
- 成功后检查状态与 Content-Type，再用符合 [SSE 规范](https://html.spec.whatwg.org/multipage/server-sent-events.html) 的解析器处理流。网络分块与事件边界可以不一致。流开始后用事件表达任务成败，不能再改 HTTP 状态码或套用整段 JSON 响应。
- 直传百分比由浏览器上传进度提供，服务器推送校验中、可用、失败等状态变化。客户端初次连接和重连读取最新状态，按媒体 ID 与状态代次忽略过期事件。任务终态、退出登录或页面卸载时终止连接。
- fetch 需要显式管理取消、重连和凭证失效。首版使用最长 8 秒的可重连事件流，小于服务端 10 秒写超时。前端单次订阅超时 15 秒。上线前还需验证会话过期与撤销、心跳、代理缓冲、慢客户端和断线恢复策略。

本地 Chromium 传输实验中，原生 EventSource 忽略了额外的 headers 选项。fetch POST 成功携带随机 Bearer 凭证，浏览器先消费第一条事件，服务器收到确认后再发送第二条。该实验使用临时服务，不代表媒体业务已上线。

## 作品与播放

统一前缀 `/api/v1`。作品 ID 和用户 ID 在 JSON 中均为十进制字符串。所有写操作要求 Bearer 登录并校验作者，版本从最新详情获取。写成功返回 HTTP 200、data 为 null，随后刷新详情。JSON 中的 version 是正整数。草稿和私密作品对非作者返回 404。

| 请求 | 参数与行为 |
| --- | --- |
| GET /videos | 最新公开作品，按 first_public_at、ID 倒序 |
| GET /users/:id/videos | 指定作者的公开作品，同上 |
| GET /me/videos | 需登录，包含本人的草稿与私密作品，按 updated_at、ID 倒序 |
| GET /videos/:id | 可匿名，返回作者、标题、简介、状态、可见性、版本、封面 URL、尺寸、时长与时间 |
| PATCH /videos/:id | version、title、description，保存完整文本 |
| POST /videos/:id/publish | 保存文本并发布，额外提交 visibility，取 public 或 private |
| PATCH /videos/:id/visibility | version、visibility，仅已发布作品 |
| PUT /videos/:id/cover?version=3 | 直接提交图片二进制，请使用 application/octet-stream，无需 multipart |
| DELETE /videos/:id/cover | JSON 含 version，恢复已生成的默认封面 |
| DELETE /videos/:id | JSON 含 version，作者重复删除幂等成功 |
| POST /videos/:id/playback | 可匿名，无请求体，返回 url、expires_at，续签调用相同接口 |

列表接受 limit（默认 20，范围 1–50）及上一页 next_cursor，返回 items、has_more、next_cursor。游标仅用于相同列表的顺序遍历。列表查询批量读取素材，播放时单独检查权限。私密首发的 first_public_at 留空，首次公开后固定。

申请配额耗尽返回 409 / 12005。参数或文本不合法返回 400 / 13001。作品状态或版本冲突返回 409 / 13002，重新获取详情后再操作。无有效封面返回 400 / 13003。请求体超出服务器硬限制可能在到达业务层前被拒绝。

默认图由 Worker 单独领取，空闲时每 2 秒检查到期任务，领取后推迟 10 分钟以便异常后恢复。草稿可先编辑，自动图或自定义图绑定均会增加版本。自定义封面最多 5,000,000 字节、单边 8192、总计 1600 万像素，重编码后长边至多 1280。列表只返回封面地址。所有签名链接都应按临时访问凭证保管。

## M4 · 主页和关注

沿用 /api/v1 前缀及统一 JSON 包装，ID 为十进制字符串。资料与关系列表公开，可附带 Bearer 凭证以获取当前查看者的关系。未提供凭证时两个标志均为 false。携带无效令牌返回 401。

| 方法和路径 | 参数与返回值 |
| --- | --- |
| GET /users/:id/profile | 返回 user 和 stats，统计字段为 following_count、follower_count、video_count，仅计正常公开作品 |
| PATCH /me/profile | 需登录，JSON 同时提交 nickname 和 bio，空串清除。昵称最多 32 字符，简介最多 200 字符 |
| PUT /me/avatar | 需登录，直接发送 JPEG、PNG、WebP 二进制，最多 5,000,000 字节。保存后重新读取主页 |
| GET /users/:id/avatar/:key | 按 avatar_url 获取 JPEG，成功返回图片，允许缓存 300 秒 |
| PUT /users/:id/follow | 需登录，无请求体，关注成功返回 following=true |
| DELETE /users/:id/follow | 需登录，无请求体，取关成功返回 following=false |
| GET /users/:id/following | 公开关注列表，时间倒序 |
| GET /users/:id/followers | 公开粉丝列表，时间倒序 |
| GET /relationships?ids=101,102 | 一次查询最多 100 个用户，按 ID 匹配 items，忽略不存在的用户，重复 ID 合并 |

user 和列表 items 中每个人包含 id、username、nickname、bio、avatar_url、following、followed_by。following 代表我关注了对方，followed_by 代表对方关注了我。两者同时为真表示互关。关系列表另含 followed_at，支持 limit（默认 20，最多 50）及 cursor。下一页沿用相同方向和用户，传入上页的 next_cursor，has_more 为 false 时结束。分页期间新关注可能需刷新首页才能看到。

| 错误码 | HTTP | 含义 |
| --- | --- | --- |
| 16001 | 400 | 自关注或非法目标 |
| 16002 | 409 | 达到关注上限 |
| 16003 | 400 | 昵称或简介不符合要求 |
| 16004 | 400 | 头像格式、大小或像素不符合要求 |
| 16005 | 400 | 列表参数或批量 ID 不合法 |

超过服务器请求体上限的请求可能在进入业务层之前被拒绝。公开范围与降级策略见[关注设计](relationships.md)。

## M5 互动接口

沿用 /api/v1、统一响应和十进制字符串 ID。只有批量查询可匿名，其他接口均需 Bearer。所有收藏夹、点赞及收藏历史始终取当前登录用户。主页 stats 增加 received_like_count。

| 请求 | 约定 |
| --- | --- |
| GET /interactions?ids=11,12 | 每次 1–100 个视频 ID。仅返回可互动作品，按 id 匹配 items。字段有 liked、favorited、like_count、favorite_count、folder_ids，游客没有个人状态 |
| PUT、DELETE /videos/:id/like | 点赞、取消，必须携带 Idempotency-Key 请求头（非零 UUID）。返回当前 liked 和本次 changed。网络重试沿用原标识，新意图换标识，去重窗口 10 分钟 |
| PUT /videos/:id/favorite | 无请求体保留已有归类，JSON 如 `{"folder_ids":["123","456"]}` 表示替换全部归类，空数组表示仅保留收藏 |
| DELETE /videos/:id/favorite | 移除关系与所有归类，重复请求幂等 |
| GET /me/folders | items 含 id、name、count，数量包括暂不可见的已收藏作品 |
| POST /me/folders、PATCH /me/folders/:id | 创建、改名。JSON 如 `{"name":"周末看"}`，名称去空白后 1–50 字符，同用户不能重名 |
| DELETE /me/folders/:id | 删除归类，不影响收藏本身 |
| GET /me/likes、GET /me/favorites | 私人游标分页。返回 items、has_more、next_cursor，默认 20，最多 50。收藏支持 folder=none 或具体收藏夹 ID，省略时查询全部 |

历史按 added_at、作品 ID 倒序，参数 limit、cursor。只能看到正常公开作品的详情，其他记录只返回 id、added_at 和 unavailable=true，可取消互动。列表不是固定快照，翻页过程中新增的内容通过刷新获取。新增互动时检查公开状态，删除或私密后不能新增；请求检查时已公开、随后才转私密的在途变更仍可生效。

错误码 17001 / 400 表示收藏夹参数、归属或重名冲突，17002 / 400 表示点赞操作标识不合法或复用到不同意图。17003 / 503 表示在线状态无法确认、并发冲突或超过积压预算，稍后使用原操作 ID 重试。不可见作品新增互动返回 404。

## M6 关注流

`GET /api/v1/feed/following?limit=20&cursor=...` 要求 Bearer Session。首次请求省略 cursor，limit 范围为 1–50。统一响应的 data 含 items、has_more、next_cursor。每条数据沿用 GET /videos 的卡片结构，个人互动和关系复用批量接口。未登录返回 401，非法游标或页大小返回 400 / 16005。使用服务端给出的 next_cursor，不根据页面长度自行计算。页面在权限复核时可能变短。

时间线按首次公开时刻和 ID 严格倒序。发起新请求时，已取消的关注、私密、下架和删除的作品不可见。翻页期间不冻结关注关系，较新的发布、刚关注的历史以及迟到的异步投递可在刷新后补齐。客户端取关成功后清空旧列表并从第一页加载。播放仍需单独请求授权。

## M7 聚合与播放授权

- GET `/api/v1/feed/latest` 允许游客访问，GET `/api/v1/feed/following` 仍需登录。均沿用 M6 的游标和 limit。返回作品按候选顺序排列，首屏最多前两条带 playback（video_id、url、expires_at），续页不附带凭证。author 可附 nickname、avatar_url。relationship 和 interaction 分别承载 M4、M5 的关系与互动字段。可选数据获取失败时对应项为 null，不能解读为确定未关注或未点赞。
- POST `/api/v1/playback/grants` 使用 JSON 请求体，例如 `{"video_ids":["123","456"]}`。一次 1–5 个十进制正整数字符串，重复 ID 只返回第一次。响应 data.items 按输入顺序包含 video_id、url、expires_at，省略无权或不存在的作品。全部不可访问时返回空数组。非法数量或 ID 返回 400 / 16005。登录用户可申请本人正常草稿或私密作品，匿名仅可申请正常公开作品。携带无效令牌返回 401。单条播放接口保持兼容。
- 上传就绪与作品响应增加 bitrate_bps，按最终文件实际字节数和时长计算平均总码率，含容器开销。原上传 size 保持申报值。Fast Start 不改变原始播放权限和签名有效期。界面保留卡片和详情页原有接口。

复现命令与原型口径见 [M7 实验](../experiments/m7/README.md)。接口验收可按 M5 说明运行 scripts/smoke-media.mjs，测试需同时启动媒体、互动、Relay 和 Feed Worker。

## M8 播放行为与历史

`POST /api/v1/playback/events` 支持游客和 Bearer。以 JSON 提交 1–32 条快照，沿用 16 KiB 请求体限制。以下时间戳仅作结构示例，真实上报使用当前时间。

```json
{
  "samples": [{
    "session_id": "7f4292a0-fe21-496c-9d3f-c6e588ae6e07",
    "video_id": "127665523172311040",
    "source": "latest",
    "started_ms": 1797600000000,
    "observed_ms": 1797600003000,
    "seq": 2,
    "position_ms": 2450,
    "watched_ms": 2400,
    "first_frame_ms": 150,
    "completions": 0,
    "replays": 0,
    "finished": false
  }]
}
```

- session_id 为一次观看的非零 UUID，重试复用同一序号和内容，后续观测增加 seq。video_id 是十进制字符串。source 可取 latest、following、detail，following 需要身份。不得提交用户 ID、有效播放标志或视频时长。
- started_ms 和 observed_ms 使用 Unix 毫秒。开始不能早于 24 小时前，观测不能超前服务器 30 秒。first_frame_ms 是自激活至首次出帧的耗时，尚未出帧时为 null。position_ms 是当前位置，watched_ms 是累计可见观看时长。completions、replays 是累计次数。finished 表示离开，之后本会话不再推进。
- HTTP 202 的 data.accepted 为已交付 Kafka 的快照条数，可能包含重复项。无权限或已不可见作品独立过滤。非法批次或时序返回 400 / 18001，凭证过期为 401，临时异常可用相同快照重试。视频详情、列表和 Feed 均有 view_count，按异步落库结果展示。
- `GET /api/v1/me/history` 仅登录用户，按最后观测时间、视频 ID 倒序返回本人当前可见的公开作品。limit 默认 20，最大 50，续页使用 next_cursor。每个作品只显示最近一次观看，卡片额外带 added_at 和 position_ms。观看记录在移动，翻页时可能需刷新。
- `GET /api/v1/videos/:id/analytics` 仅已发布作品的作者可见，其他人返回 404，未登录返回 401。data.since 为当前分钟往前 59 分钟，items 为按 minute 和 source 聚合的非空桶，包含 impressions、starts、views、completed、skips、replays、watched_ms。完播率以实际起播为分母，平均观看时长包括重播时间。

## M9 评论与回复

统一前缀 `/api/v1/videos/:id/comments`。作品卡片、详情和 Feed 增加 `comment_count`，包括尚未删除的主评论与回复。游客可读。附带有效 Bearer 时返回本人点赞态和管理权限。所有写操作都需登录，当前不可见作品返回 404。

| 方法与相对路径 | 说明 |
|---|---|
| GET 根路径 | `sort=latest`（默认）或 `hot`，只返回主评论以及仍有有效回复的占位 |
| GET `/:comment/replies` | 指定本作品的根评论，按时间正序返回整串回复；不传 sort |
| POST 根路径 | `Idempotency-Key` 传非零 UUID，JSON 如 `{"body":"这段用什么拍的？"}`。回复时加 `"parent_id":"具体评论ID"`，可以回复楼内回复。返回 data.id |
| PUT / DELETE `/:comment/like` | 无请求体，需 Idempotency-Key（非零 UUID）。操作标识按用户和分区去重 10 分钟，新意图换标识。返回 liked、changed。本人状态即时覆盖，列表的 like_count 与热门排序异步更新 |
| DELETE `/:comment` | 删除自己的评论，或由视频作者移除。重复删除幂等，其他用户不可删除 |

两种列表均可用 limit（1–50，默认 20）与上一页的 next_cursor。返回 items、total（整个视频的有效评论数）、has_more、next_cursor。游标包含作品、根评论、排序方式和排序边界，不得跨列表使用。首轮不传游标。统计与每页数据来自同一数据库快照。多次请求间没有冻结排行榜。

有效条目含 id、body、author、created_at、deleted、like_count、liked、reply_count、can_delete、is_creator。楼内条目还含 root_id、parent_id；直接父评论仍可见时包含 reply_to。删除的主评论只保留 id、created_at、deleted、reply_count，前端显示占位，不恢复作者和正文。客户端应将正文作为纯文本。

空白正文、超过 500 个 Unicode 码点、非法父 ID 或缺少请求标识返回 400 / 19001。重试沿用同一个请求键和相同正文、目标，换内容或尝试恢复已删除的评论返回 409 / 19002。非法分页参数为 400 / 16005，越权、跨作品回复或目标已删除为 404。

## M10 准入

超过用户或 IP 额度返回 429（10003）。并发或 State 水位保护返回 503（10008），点赞队列背压返回 503（17003）。等待 Retry-After 指示的秒数后再重试，同一意图沿用原 Idempotency-Key。额度与资源策略详见[准入设计](protection.md)。
