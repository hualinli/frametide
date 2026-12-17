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

[媒体上传接口](uploads.md)使用 12xxx，后续预留 13xxx 给作品、14xxx 给互动、15xxx 给 Feed。新错误在 [apperr](../internal/apperr/error.go) 定义公开内容，在 [response](../internal/httpapi/response/response.go) 登记 HTTP 映射并补测试。包装错误的上下文仅供内部诊断，只有登记过的公开文案能进入响应。不得将请求体、原始密码、完整令牌、签名 URL、数据库错误或堆栈放进业务消息。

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
