# 评论点赞异步化决策

## 分区和容量

[原型、方法与原始数据](../experiments/m9/README.md)覆盖 108 组突发积压消费。16 分区，每批上限 500，2048 条评论均匀分布时，按评论分区每秒排空 28.21 万条，按用户 4.28 万条。65536 条评论中单条占 90% 时，四路分摊每秒 11.80 万条，按评论 10.76 万条。后者避免消费者之间争抢同一评论，普通流量下合并更多更新。选择评论 ID 分区，保留四路作为热点积压时的备选。实验不代表 HTTP 或持续写入容量。

视频保留用户分区、原有键和游标。两类点赞共享 State Redis、PostgreSQL 和同一 Worker 程序，分别启动进程，使用独立 Stream、进度、连接池和积压保护。Redis 内存与 CPU 仍共享，关注分区积压和最老事件年龄。更改分区函数前须排空旧队列。

## 一致性

请求检查公开作品及未删除评论。Lua 校验代次和幂等键，更新用户近期记录、Pending 并追加事件。列表按评论分区批量读取当前用户的覆盖状态，冷数据取持久化关系。点赞状态即时可见，计数及热门排序允许滞后。保留 comments.likes 和热门索引。关系表分别维护，通用消费进度以业务类型和分区为键。

消费事务按评论 ID 升序锁定，按用户和评论合并最终操作，按实际关系变化更新计数并提交游标。消费先提交时，删除事务随后清零；删除先提交时，消费者跳过该评论，仍推进游标并按事件版本清理 Pending。删除不可逆、ID 不复用。并发删除时已接收的点赞可能失效，删除占位永远不展示点赞状态。私密或下架期间禁止新操作，保留已有数据。

删除事务清空正文和计数，并写入 Outbox。Kafka 后台分批清理关系，允许重复执行。对账忽略已删除目标的残留关系。用户近期缓存按容量或 TTL 淘汰，无需遍历用户。无需新触发器、分布式锁或 Redis 删除标记。

## 升级和回滚

停止旧 API、旧互动 Worker 和旧 Relay，再执行 `make dev`，同步更新前端。原视频 Worker 认领全表，不能与按业务认领的新版本混用。000010 保留既有视频游标、代次和 fence，增加 16 行评论进度。视频沿用原键和事件字段。已有评论关系和赞数无需回填。新前端对 PUT 和 DELETE 均发送 Idempotency-Key，响应只含 liked 和 changed。

手工部署使用 `make migrate` 和 `make comment-up`，后者创建 frametide.comment.deleted。启动新版 API、Relay 和以下进程，其他服务沿用原有部署。

| 命令 | 用途 |
|---|---|
| `make interaction-worker` | 默认 video，使用用户 ID 分区 |
| `make comment-like-worker` | 同一个程序带 --target=comment，按评论 ID 分区 |
| `make comment-cleaner` | 独立 Kafka 消费组，每批最多移除 2000 条点赞关系，目标仍有效时跳过 |

每类点赞只运行一个进程，内部各 16 个协程。新进程启动时接管同类所有分区。清理消费者按至少一次投递处理，失败时重试当前消息。关系删除按批提交，重复消费不会重复扣减计数。Kafka 仅用于清理，点赞主链路只使用 Stream。

回退前停止新写入，等待两类 Stream 游标追平、Pending 清理完成、Outbox 排空和清理消费组无积压。先备份 PostgreSQL 和 Redis State，再停相关进程，回退 000010、API、前端及 Worker。降级脚本会删除评论进度。后续重新升级时不可让旧的评论 Stream、近期缓存或幂等键与全新游标混用，需要单独归档并重置评论命名空间。保留视频和会话数据。

## 读取、容量和运行检查

当前实现复用 [Engine](../internal/interaction/likes.go)、[Lua 与状态读取](../internal/interaction/state/online.go)、[消费循环](../internal/interaction/worker.go)和[进度保护](../internal/interaction/postgres/cursors.go)。[评论落库](../internal/interaction/postgres/comments.go)根据实际插入和删除的关系聚合净增量。只有删除和批量刷库会竞争目标评论的写锁。评论点赞不会增加作者的视频获赞数。

评论列表仅对登录用户的有效条目按分区发送一轮 Pipeline，未知状态批量回源，再检查各分区的用户代次。并发变化时重读。Redis State 不可用时返回忙，避免把过期关系返回给用户。每用户在每个评论分区内最多保留 1000 条近期记录，点赞后 7 天过期，最多允许 2048 个在途目标。操作标识在用户和分区内去重 10 分钟。每分区 Stream 到 100000 条时拒绝新变更。共享实例仍可能受总内存耗尽影响，Redis 未持久化的变更存在丢失窗口。

视频指标保留 `frametide_like_` 前缀，评论使用 `frametide_comment_like_`。stream_entries 包括已提交锚点。oldest_seconds 是游标之后首条消息的年龄，结合 sample_timestamp_seconds 判断样本是否过期。mutations_total 按分区和结果记录 Lua 尝试，包含代次重试，不能当作请求总量。下式观察五分钟内评论分区拒绝速率。

```promql
sum by (partition) (rate(frametide_comment_like_mutations_total{result="rejected"}[5m]))
```

[集成测试](../integration/likes_test.go)覆盖不同业务的接管隔离、同键冲突、分区缺失、跨分区批量读、连续切换、过期清理、游标重放和删除后消费。[评论测试](../integration/comment_test.go)覆盖删除回滚、占位屏蔽、跨批清理和重复消息。联调与对账命令见 [M9](m9.md#实现与验收)。
