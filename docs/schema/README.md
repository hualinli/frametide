# 从上传到回收的数据库设计

运行时以 [db/migrations](../../db/migrations) 为准。下文的 SQL 实验保留将来接入 Outbox、换源等设计。M3.2 的 000003 增加 first_public_at 与 generated_cover_media_id，原 cover_media_id 存自定义图。000004 增加 cover_due_at，按到期索引领取截帧任务，并为已有草稿补图。

[设计目录](../README.md) · [媒体状态图](../media.md) · [条件写入实验](../upload-strategies.md) · 2026-12-16

**设计与实现进度。** [正式迁移 000002](../../db/migrations/000002_media.up.sql) 已包含媒体和作品两表。此目录供隔离测试和设计评审，包含未上线的 Outbox 与扩展表，不要在开发库重复执行。现有 `users` 表不变。RustFS 的签名条件写入、异步校验、独占素材、云端草稿和状态补偿已确定。本版将业务判断移到纯 Go 领域方法，SQL 只负责读写、事务与并发控制。

## 先约定业务与存储的边界

| 层 | 责任 |
| --- | --- |
| [media](../../internal/media/asset.go) | 校验媒体探测结果，处理状态流转、签名期限、任务租约、版本、回收时间 |
| [video](../../internal/video/video.go) | 核验作者、素材用途、作品状态及版本，判断能否播放、是否发分发事件，返回需要解除绑定的素材 ID |
| 应用服务（已接入上传） | 通过 [UoW](../architecture.md#跨模块事务) 划定边界，加载快照，传入可信用户、时间和任务凭证，调用领域方法和仓储，检查写入行数，提交后投递任务 |
| UoW 持久化实现（已接入上传） | 开启事务、构造绑定同一事务的仓储、处理提交和回滚 |
| Repository（SQL 草案） | 参数化读写、行锁、版本比较。保留普通外键、非空、唯一性和最基本数值约束兜底 |

约束异常代表数据冲突或程序缺陷，应回滚并记录。禁止靠捕获唯一键冲突认定请求已经成功，禁止通过外键报错判断素材能否绑定。状态、时钟、令牌、重试次数、事件内容都由 Go 明确传入。本草案不使用触发器、生成列、数据库业务函数、默认值或级联修改。

## 一条视频需要哪些记录

假设小林上传文件 A。先生成素材 ID 101，并预留作品 ID 11。此时只有一行素材，草稿箱里还没有作品 11。Worker 校验通过后新建作品 11，引用 101。作者接着上传封面 103，再用文件 B 换源。B 的素材 ID 为 104，成功后作品仍为 11，引用变成 104 和 103。旧文件 101 单独回收。以后点赞和转发只认作品 11。

```mermaid
erDiagram
    users ||--o{ media_assets : owns
    users ||--o{ videos : authors
    videos o|--o| media_assets : source
    videos o|--o| media_assets : cover
    videos ||..o{ outbox_events : publishes
    videos ||--o{ video_topics : tagged
    topics ||--o{ video_topics : groups
    videos ||--o| video_stats : aggregates
    users ||--o{ watch_progress : watches
    videos ||--o{ watch_progress : resumes
```

图中封面连线概括自动图和自定义图。草稿可暂无封面，发布前必须就绪。删除时清空源和两张封面的引用。Outbox 的聚合 ID 是逻辑关联，其他表的引用由 PostgreSQL 外键约束。

| 落地顺序 | 表 | 职责 |
| --- | --- | --- |
| 首版 | `media_assets` | 每次独立上传一行，保存对象位置、校验结果、异步任务和安全回收时间 |
| 首版 | `videos` | 每个作品一行，草稿与发布共用 ID，保存作者、当前素材、内容、可见性与版本 |
| 首版建议 | `outbox_events` | 只保存必须可靠传播的业务事实，本稿仅首次公开发布写一条 |
| 按功能启用 | `topics`、`video_topics` | 话题字典和多对多关系 |
| 按功能启用 | `video_stats`、`watch_progress` | 持久化聚合数和登录用户上次播放进度 |

[首版建表](media.up.sql)与[回滚](media.down.sql)可独立使用。后四张表有单独的[扩展 DDL](optional.up.sql)和[扩展回滚](optional.down.sql)。暂不拆上传会话表、草稿表、引用计数表和媒体任务表。单次 PUT 对应一个素材，校验与回收互斥，直接利用当前状态即可重建任务。将来需要分片、转码多清晰度或并行任务时再拆。

## 1. media_assets

| 字段 | 用法 |
| --- | --- |
| `id`、`owner_id` | 素材雪花 ID 和归属账号。只从登录身份取 owner |
| `upload_request_id` | 客户端为一次申请生成 UUID，与 owner 联合唯一。申请超时重试必须沿用同一个值。若用途、目标或声明大小有变化，要求发起新申请 |
| `kind`、`target_video_id`、`expected_video_version` | source、generated_cover 或 custom_cover。首次投稿由服务端预留新作品 ID，期望版本为空。换源或设置封面必须指定现有作品及版本 |
| `bucket`、`object_key` | 组合唯一且不可变。对象键由服务端生成，不使用用户名或原始文件名，不存预签名 URL |
| `declared_bytes`、`actual_bytes`、`etag` | 申请时声明，确认时读 HEAD 结果，校验时复核。ETag 用于比对对象标识，不充当文件哈希 |
| `content_type`、`width`、`height`、`duration_ms`、`video_codec`、`audio_codec` | 由 Worker 对实际文件探测。视频限制 500,000,000 字节、1,000–300,000 毫秒、MP4/H.264，可无声或 AAC。自定义封面限 5 MB，接受 JPEG、PNG、WebP |
| `state`、`state_version`、`failure_code` | Go 在状态变化时增加代次。失败原因保留稳定错误码，回收后仍能解释失败。重投不增加状态代次 |
| `put_expires_at`、`confirm_deadline` | 该对象最后允许 PUT 的截止时间和上传确认截止时间。首张签名 30 分钟，申请起 24 小时内确认 |
| `next_check_at`、`attempts` | 下一次检查或补发时间、本状态的执行尝试数。每次扫描不应更新仍未到期的记录 |
| `lease_token`、`lease_until` | 一次执行的租约。执行中和提交时都要核对凭证。过期接管会换 token，旧 Worker 即使拿着同一代消息也不能提交结果 |
| `created_at`、`updated_at`、`verified_at` | 申请、最近变更、校验通过时间 |
| `delete_not_before`、`deleted_at` | 最早允许物理回收的时间、确认对象已不存在的时间。作品删除时间另计 |
| `revision` | 媒体行乐观锁。每次写入都增加，包含签名续期、租约领取、补偿调度。与 Kafka 消息里的状态代次分离 |

### 为什么提前预留作品 ID

首次申请时还没有可引用的作品行，所以 `target_video_id` 是绑定意图，不设反向外键。在首次申请时，应用生成新的雪花 ID 并固定在素材记录上，不接受客户端指定首发作品 ID。两个不同的申请即使上传相同文件也会生成两份素材，同一申请重试则返回原素材。若重试确认时草稿已经存在，返回已有作品，即使它后来改过源也不能重新绑定旧文件。

首版建议先有视频草稿再上传自定义封面。申请换源或封面时须查作者和目标状态，异步完成时再校验。仅靠传入目标 ID 无法证明操作权限。

### 谁来防止错绑

应用服务在同一事务中读取作品和待绑定素材。新建草稿时通过 `video.NewDraft` 检查首次投稿意图。已有作品通过 `Video.Replace` 检查作者、素材归属、用途、目标作品、就绪状态和预期版本。每个素材的目标作品、用途和对象键只在创建时写入。即使数据库去掉全部业务兜底约束，错误的绑定也会在 Go 层被拒绝。

存储层只保留两个普通素材外键和各自的唯一约束。它们无法阻止同一素材进入另一种用途的列，也不检查所有权，应用必须负责。回收前用锁定的作品快照核实引用已经解除，不能用“数据库没有报错”替代这个判断。

首次申请的幂等需要处理尚无记录可锁的情况。首版建议所有申请入口先在短事务中锁定所属账号行，再按 owner 和请求 ID 查询已有记录，Go 比较输入并决定返回原结果、拒绝冲突或创建。这样同一账号的申请会串行，后续若压力明显再改为更细粒度的协调。只在事务外先查再插会留下并发窗口。

## 2. videos

| 字段 | 用法 |
| --- | --- |
| `id`、`author_id` | 作品雪花 ID、作者 ID，不可变。所有 BIGINT ID 在 HTTP 与 JSON 消息中均用字符串 |
| `source_media_id`、`cover_media_id` | 当前已校验素材。草稿可换源，已发布作品仅允许更换封面。删除时同时清空 |
| `title`、`description` | 上限 100 和 2,000 字符。允许先建空草稿，发布时标题必填 |
| `status` | draft、published、deleted。不能撤回发布，删除为终态 |
| `visibility` | private 或 public。草稿默认 private，首次发布明确选择。转私密再公开保留原发布时间，不产生第二次分发 |
| `moderation` | normal 或 removed。下架优先于作者设置，首版播放查询对下架作品一律拒绝 |
| `version` | 从 1 开始，由 Go 在每次实际变更时加 1。修改时带上读取时的版本，零行更新需要区分重试、冲突与无权访问 |
| `created_at`、`updated_at`、`published_at`、`deleted_at` | 建草稿、最近修改、首次发布、业务删除。删除草稿没有发布时间，删除已发布作品保留它 |

状态在 Go 中使用有类型的常量，数据库存短文本。Go 零值的可选时间、版本、引用 ID 和令牌由仓储映射为 SQL NULL。应用统一提供 UTC 时间，并在取得锁后重新取当前时间判断截止期限。以后接入 GORM 时使用独立存储模型或显式参数化 SQL，禁用自动时间戳，不嵌入 gorm.Model，不使用 Before/After Hook、隐式软删除、Save 回退插入和省略零值的结构体更新。

[上传服务](../../internal/upload/service.go)和[媒体 Worker](../../internal/upload/worker.go)已接入领域规则。仓储从可信数据构造快照，禁止将用户 JSON 直接反序列化为领域对象。修改只持久化该动作明确允许的字段。绕开 Go 直接执行 SQL 可能写入非法状态，这是选择应用层治理的代价。后台脚本和 Worker 必须复用相同规则。

## 3. 事务与消息边界

SQL 样例见[上传、任务、播放、删除](operations.sql)与[发布](publish.sql)。PREPARE 仅用于独立验证参数绑定。业务操作由应用层串联。以公开发布为例，以下是事务内的 Go 伪代码。

```go
return s.uow.WithinTx(ctx, func(r PublishRepositories) error {
    v, err := r.Video.Lock(ctx, videoID)
    if err != nil { return err }
    source, err := r.Media.Lock(ctx, v.SourceID)
    if err != nil { return err }
    oldVersion := v.Version
    dispatch, err := v.Publish(actor, expectedVersion, visibility, source, s.clock.Now())
    if err != nil { return err }
    n, err := r.Video.StorePublication(ctx, oldVersion, v)
    if err != nil { return err }
    if n != 1 { return video.ErrConflict }
    if dispatch {
        return r.Outbox.Append(ctx, NewPublishedEvent(v))
    }
    return nil
})
```

事务由调用方控制，任一步返回错误都回滚。仓储只执行一次 `WHERE id = ? AND version = ?` 比较写入。版本不匹配返回零行，由 Go 重读当前结果，区分重复请求和过期编辑。丢失更新无法靠一次 Go 内存检查预防，版本比较必须与写入原子完成。

| 动作 | 一个事务内完成 | 事务外执行 |
| --- | --- | --- |
| 申请 | 按账号和请求 ID 创建 pending 素材，记录真实签名到期上界 | 签名中必须包含 `If-None-Match: *`。只有到期上界已经持久化才把 URL 返回给客户端 |
| 确认 | 仅允许本人、未过期的 pending 条件更新为 verifying，留出下次补偿时间 | 先在事务外 HEAD，提交后通知 Kafka，返回 202。超过大小限制从 pending 直接转入 failed 并安排清理，不能开放预览 |
| 首次校验成功 | 校验执行令牌，素材变 ready，同时插入同作者、同目标 ID 的草稿 | ffprobe 在事务外运行，确认实际内容符合约束才调用成功路径 |
| 换源或改封面 | 先锁作品检查作者、状态、预期版本，再检查任务令牌。新素材就绪、切换作品引用、旧素材进入回收在同一事务完成 | 若目标过期，旧引用不动，当前 Worker 仅将未绑定的新素材转待回收。临时网络错误可重试 |
| 发布 | Go 检查 draft 后按旧版本条件写入。公开发布写一条 Outbox，写失败整体回滚。私密发布不分发 | 投递成功后清理 Outbox，消费者按事件 ID 去重。分发前还要核对当前可见性 |
| 播放 | 通过作品 ID 读取作品与当前源文件，由 Go 判断权限，允许游客看正常公开作品，作者可预览自己的正常草稿和私密作品 | 按查询得到的对象签短时 GET，续签重新校验。签发不写播放量，不信任客户端提交的键名 |
| 删除 | 在事务中标记作品删除、解除引用、把原视频源和封面置为 recycling。重复删除不产生新任务 | 立刻停止新授权。仅在安全期限到达后调用 RustFS，确认结果后才标记素材 deleted |

**事务实现约定。** 同时修改作品和已有素材时，统一按作品在先、素材 ID 升序在后的顺序加锁。以实际影响行数判断变更，失败时回滚。换源先查作品再把素材置为 ready，避免提交无引用的 ready 素材。不同设备若同时改标题和换源，本稿选择保守的整行版本冲突，后完成的编辑需刷新后重试。若这类冲突频繁，再拆出独立的素材版本。

**任务和事件各自保留什么。** 校验与回收使用方案 C，消息携带媒体 ID、动作和状态代次，消费者重新读取快照并由 Go 校验。领取、外部执行、条件提交分三步。抢到租约才能执行，完成时同时匹配代次、令牌和未到期时间。超时补发分批使用 [SKIP LOCKED](https://www.postgresql.org/docs/18/sql-select.html)，仅在短事务内推迟下一次检查时间。正常路径不轮询全部素材，也不持锁等待 Kafka。

发布采用[事件设计](../events.md)中的低频可靠事件路径。建议先用一个批量 Relay，读取小批待发记录，收到 Kafka 确认后仅按成功 ID 删除。不逐行更新已发标志，不用最大 ID 跳过尚未提交的较小 ID。Go 依据已提交的作品状态处理重复发布，消费端仍要处理重复投递。

**条件写入的边界。** 同一对象的 PUT 截止时间只能在 pending 阶段延长，绝不能超出确认期限。续签和确认使用同一行条件更新，防止持久化后又发出更晚到期的签名。412 只代表对象已存在，仍需校验。回收下界取当前时间与最后 PUT 期限加安全余量中的较晚者。应用在领取任务和发起实际删除前均应复核安全期限。旧 GET 在剩余有效期内可能继续读取，签名过期前已启动的长传输需要另行核对。保留已删除对象的定位信息并定期复查迟到写入。参见[真实 RustFS 实验](../upload-strategies.md)。

## 4. 查询和扩展

- **草稿箱**按作者、修改时间、ID 倒序。作者公开作品按首次公开时间、ID 倒序。最新公开视频使用仅包含已发布、公开、正常作品的部分索引。续页用相同两列做严格小于比较。关注流来源与跨页去重另见 [Feed 设计](../feed.md)。
- **媒体后台**区分待确认过期扫描与异步任务补偿。过期任务只找超时 pending，和确认竞争同一行。failed 与 expired 由清理任务转入 recycling 并设置安全时间。定期只查到期批次，重试采用退避。
- **话题**由 Go 先规范化名称、去重并计算关联差集，`(video_id,topic_id)` 联合主键兜底，用反向索引查话题作品。话题关联不会授予阅读权限。热门话题时间线等测得瓶颈再单独设计。
- **播放和统计**分离。登录用户才保存进度，按用户与视频覆盖上次位置，迟到上报不能覆盖更新的观看时间。拖动允许进度倒退。播放统计按有效观看聚合，Range 请求和获取签名均不算播放。批次去重由消费链路补充，扩展表本身没有提供精确一次保证。

## 5. 复现验证

从项目根目录运行 `./docs/schema/check.sh`。先运行 [media 单测](../../internal/media/asset_test.go) 和 [video 单测](../../internal/video/video_test.go)，再使用无网络、无宿主数据挂载的临时 PostgreSQL 18.6 实例执行 [users 迁移](../../db/migrations/000001_users.up.sql) 和本草案，无须应用 DSN。

- 纯 Go 验证跨作者、目标错误、用途错误、迟到换源、发布不可逆、私密和下架权限、过期租约、签名窗口以及重复删除。全程不需要数据库。
- [存储验证](check.sh)检查没有自定义触发器，显式事务回滚后草稿仍为版本 1。三个独立会话争写版本 1，第一次写入影响一行，另一次发布和迟到换源均影响零行。最终保留原素材与一条事件。另验证过期行版本不能覆盖新租约、解除引用和回滚重建。
- SQL 测试使用显式固定输入验证存储行为，不代表已接通 Go 服务、真实媒体校验或 Kafka 消费。索引效果也需实际业务流量验证。
