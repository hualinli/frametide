# 第三讲 · 一条评论多一个赞，PostgreSQL 写了什么？

[第二讲](../02-mvcc-joins/README.md)从读请求看 MVCC。这次用两个会话盯住同一条评论，沿着堆页、五棵 B-tree 和 VACUUM 跟踪一次写入。实验使用 PostgreSQL 18.6，结果只代表下面的可控负载。

实验固定使用迁移 000009。[后续迁移](../../../db/migrations/000013_reply_index.up.sql)将楼中楼索引缩至未删除回复。主评论更新少写一棵树，热门索引仍会阻止 likes 更新走 HOT。下文记录改动前的基线。

## 1. 从一次点击到一次 UPDATE

[点赞 Worker](../../../internal/interaction/postgres/comments.go#L31) 在一批内按 (评论, 用户) 保留最后的目标状态。在同一事务里推进消费进度、按 ID 排序锁定未删除评论，再根据关系表实际发生的变更计算增量。以下将参数展开，省略关系表 SQL 的具体值。

~~~sql
SELECT id FROM comments WHERE id IN (1) AND deleted_at IS NULL
ORDER BY id FOR UPDATE;

-- 点赞用 INSERT ... ON CONFLICT DO NOTHING RETURNING comment_id
-- 取消用 DELETE ... RETURNING comment_id
UPDATE comments c SET likes=c.likes+x.d
FROM (VALUES (1::bigint,1::bigint)) x(id,d)
WHERE c.id=x.id;
~~~

同一批中，评论 1 新增 80 个赞、取消 79 个赞，关系变化 159 条，评论只更新一次。若两边都是 80，Go 跳过净增量为零的行，仍然有锁、关系和消费进度的成本。跨批次会再次更新。行锁让点赞与删除串行化，HOT 解决的是另一个问题，即新版本能否复用旧索引入口。

[热门分页](../../../internal/comment/postgres/read.go#L55) 按 likes、created_at、id 降序，后续页用三个值构成的元组做小于比较。[迁移](../../../db/migrations/000009_comments.up.sql#L17) 为此维护有序索引。

~~~sql
CREATE INDEX comments_hot ON comments
(video_id, likes DESC, created_at DESC, id DESC)
WHERE root_id IS NULL;
~~~

固定 video_id 后可以按热度顺序读取并提前停止。代价是 likes 从 10 变成 11 时，排序键发生变化。即使排名没有超过任何其他评论，仍需插入新键。索引名里的 hot 指热门，数据库里的 HOT 是 Heap-Only Tuple。

## 2. 看见两个版本

[页级脚本](versions.sql) 插入一条主评论、一条回复。会话 A 使用 REPEATABLE READ，先查询建立快照。会话 B 锁定主评论并执行上面的 UPDATE 后提交。[原始输出](versions.txt) 中的 TID 为 (堆块号, 页内行指针编号)。

~~~text
A 再读       id=1  likes=10  ctid=(0,1)
B 新快照     id=1  likes=11  ctid=(0,3)

页内槽位      xmin   xmax   t_ctid   关键信息
1             761    766    (0,3)    旧版本，指向后继
3             766    766    (0,3)    新版本，XMAX_LOCK_ONLY
~~~

1. B 锁行会记录锁信息。执行 UPDATE 时，旧版本保留原值，元组头记录更新事务和后继位置。新版本有自己的行指针，xmin 为创建它的事务。这里两个版本都在第 0 页。
2. 查询返回的 ctid 标识所读版本自身，pageinspect 读到的 t_ctid 可以指向后继。新版本的 xmax 非零仍能读到，判断时必须结合锁标志、事务状态和快照。提交后旧快照依旧能看到旧值。
3. 堆页发生写入也会清掉已有的 all-visible 标记。联系第二讲，同一页上其他行的 Index Only Scan 也可能需要回表验证可见性。

本次 EXPLAIN ANALYZE 显示两行小表走 Seq Scan，子节点实际找到 1 行。顶层 Update 输出 0 行，因为没有 RETURNING。WAL 为 6 条记录、479 字节，只覆盖这条 UPDATE 的执行，不包含单独的锁查询、关系变更和事务提交。整页镜像、页分裂和检查点都可能改变数字。判断更新了哪些索引直接看叶页。

| 索引 | 主评论旧 → 新 | 回复旧 → 新 | 原因 |
|---|---|---|---|
| comments_pkey | 1 → 3 | 2 → 4 | id 相同，物理地址变化 |
| comments_author_id_request_id_key | 1 → 3 | 2 → 4 | 幂等唯一键相同，物理地址变化 |
| comments_latest | 1 → 3 | 无 | 只包含主评论 |
| comments_hot | 1 → 3 | 无 | 只包含主评论，排序键变化 |
| comments_thread | 1 → 3 | 2 → 4 | 谓词仅要求 deleted_at IS NULL，未删除主评论也在内 |

表中省略块号，箭头表示新增指针，旧指针暂时保留。热门索引叶页此时依次指向 (0,3)、(0,1)，新版本排在前面。普通 B-tree 扫描通过堆验证可见性，唯一索引允许同一逻辑行的多个物理版本共存。非 HOT 更新时，沿旧索引入口无条件跟随后继会把查 likes=10 的请求带到 likes=11 的版本。PostgreSQL 对这次更新统一为所有符合条件的普通索引写新入口，包括键值没变的主键。

## 3. 为什么同页也会失败？

[HOT 的条件](https://www.postgresql.org/docs/18/storage-hot.html) 同时包括原页有足够空间、实际变化的属性没有被阻止 HOT 的索引引用。这里全部是 B-tree，判断还涉及 INCLUDE 列、表达式及部分索引谓词。BRIN 等汇总索引有例外。

- 同一页更新回复的 likes，统计从 1 次更新、0 次 HOT 变为 2 次更新、0 次 HOT。PostgreSQL 按表收集可能影响索引的列，即使这条回复不满足热门索引谓词，likes 仍会挡住 HOT。真正插入索引时才按行判断谓词，因此只新增三个入口。
- 释放快照并清理后，改主评论 body，保留全部索引，HOT 成功。在实验库删除 comments_hot 后再改 likes，也成功。累计 4 次更新、2 次 HOT、0 次跨页。
- 最后一次清理后，主键仍指向槽 3，槽 3 的 lp_flags=2、lp_off=2，即 LP_REDIRECT 指向槽 2。此时 SQL 读到 (0,2) 的 12 赞。页内旧内容可回收，索引入口仍能找到新版本。HOT 也产生新堆版本及 WAL。

## 4. 拆开空间和索引两个变量

[批量脚本](churn.sql) 每组重建 10,000 条主评论，同视频、同时间、正文 80 字节。每条语句更新 id 能被 10 整除的 1,000 条，独立提交 20 次。关闭实验表 autovacuum，允许正常页内剪枝。三轮中位数如下，详见[输出](churn.txt)。

| 热门索引 | 堆 fillfactor | 更新数 | HOT | 跨页 | WAL 字节 |
|---|---:|---:|---:|---:|---:|
| 有 | 100 | 20,000 | 0 | 18,498 | 14,802,912 |
| 有 | 80 | 20,000 | 0 | 0 | 11,191,528 |
| 无 | 100 | 20,000 | 1,515 | 18,485 | 11,675,184 |
| 无 | 80 | 20,000 | 20,000 | 0 | 2,028,808 |

固定索引看前两行，堆页预留空间改善了局部性，仍需维护索引。固定无热门索引看后两行，原页放不下时也无法 HOT。固定 80 比较，WAL 相差约 5.5 倍，包含少维护一棵树和其余索引可复用两部分收益。WAL 用隔离实例插入位置差测量，包括事务开销。没有测 Redis、关系表、并发锁等待或热门读请求，不能据此推算 API 吞吐。降低表 fillfactor 会增加初始堆页数，现有满页也不会自动重排。

## 5. 旧版本什么时候才能清掉？

重新装入 10,000 条，保留五棵索引。A 先固定快照，B 分 30 次提交共 30,000 次行更新。A 仍读到总赞数 0，B 读到 30,000。下表单位为 KiB，热门索引已包含在全部索引中。

| 阶段 | 堆 | 全部索引 | 热门索引 | dead | 堆空闲 | 热门索引已删除页 |
|---|---:|---:|---:|---:|---:|---:|
| 初始 | 1,784 | 2,800 | 880 | 0 | 1.17% | 0 |
| 持有快照，执行 VACUUM | 7,112 | 6,304 | 3,488 | 30,000 | 0.84% | 0 |
| 只释放快照 | 7,112 | 6,304 | 3,488 | 30,000 | 0.84% | 0 |
| 再次 VACUUM | 7,112 | 6,304 | 3,488 | 0 | 74.91% | 311 |
| REINDEX TABLE | 7,112 | 1,992 | 504 | 0 | 74.91% | 0 |

[pgstattuple](https://www.postgresql.org/docs/18/pgstattuple.html) 的 dead 口径与 VACUUM 的全局可回收判断不同。A 只需要最初版本，但回收边界保守地受老快照限制，期间产生的中间版本也可能被保留。结束事务推进了回收边界，实际清理由后续剪枝或 VACUUM 完成。短事务场景不应照搬这里的积累速度。

普通 VACUUM 清理可回收版本及其索引引用、维护空闲空间和可见性信息。这里显式开启 INDEX_CLEANUP，第二次关闭堆尾截断以观察内部复用。通常空闲页留给后续写入，普通 VACUUM 有机会截去连续空堆尾。已删除索引页满足安全条件后可以复用。索引内部也有[按需删除旧版本等机制](https://www.postgresql.org/docs/18/btree.html)，插入新入口并不必然分裂叶页。

膨胀要看同等活数据下额外占用及其复用情况。此处热门索引叶密度从清理后的 45.51% 上升到重建后的 89.01%。初始数据按相同时间、递增 ID 逐行插入，最初的树也没有批量重建后紧凑。不要把 3,488 与 504 的全部差值都算作死元组。REINDEX 只重建索引，VACUUM FULL 才会重写堆并重建索引，需额外空间和强锁。两者均不适合作为每轮更新后的常规操作。详见[日常清理](https://www.postgresql.org/docs/18/routine-vacuuming.html)。

## 6. 回到项目

先保留热门索引和批内合并。用[累计统计](https://www.postgresql.org/docs/18/monitoring-stats.html)做两次采样，按增量计算 HOT 比例和跨页比例。n_dead_tup 是估值，表级统计也混入其他更新。

~~~sql
SELECT n_tup_upd,n_tup_hot_upd,n_tup_newpage_upd,n_dead_tup,
       last_autovacuum,autovacuum_count,
       pg_relation_size(relid) AS heap_bytes,pg_indexes_size(relid) AS index_bytes,
       pg_relation_size('comments_hot') AS hot_index_bytes
FROM pg_stat_user_tables WHERE relid='comments'::regclass;
~~~

若死元组持续增加，先看长快照与 autovacuum 进度。若清理后空间可复用且大小趋稳，暂不重建。若热门排序写入确实主导 WAL 和延迟，可对比窄的主评论排名表与当前实现。排名表里更新已索引的 likes 仍然难以 HOT，收益来自隔离宽正文和无关索引，代价是额外的读取、删除同步和可能的排名延迟。

## 复现

在本目录运行 bash lab.sh，需要 Docker、openssl 和 postgres:18.6 镜像。脚本创建无网络的一次性容器，用[最小依赖表](setup.sql)加载项目迁移，依次运行两个实验并覆盖本目录的两个 txt 文件，退出时停止并移除容器。不要在业务库直接执行 SQL 文件，其中包含 TRUNCATE、DROP INDEX 与 REINDEX。

[pageinspect](https://www.postgresql.org/docs/18/pageinspect.html) 输出只检查两行实验中的第 0 个堆块和各索引第 1 个块。三列统计依次为 updates、HOT、跨页，堆行依次为 lp、lp_flags、lp_off、xmin、xmax、t_ctid、标志。churn.txt 的 counts 为组名、填充率、轮次、更新数、HOT、跨页、WAL 字节，sizes 为阶段、堆字节、全部索引字节、dead、堆空闲百分比、热门索引字节、叶密度百分比、已删除页数。事务号、槽位、WAL 和时间可能因运行环境变化。
