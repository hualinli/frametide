# 第二讲 · MVCC、扫描与三种连接

沿用[第一讲](../01-feed/README.md)的 Medium 数据。先看一个现象：同一条查询里，两个 Index Only Scan 的 Heap Fetches 分别是 2 和 0。然后看另一条查询：执行器在同一棵计划树上同时选择了 Merge Join、Nested Loop 和 Hash Join。这里区分两个问题：如何拿到单个输入的行，如何把两个输入匹配起来。

## 1. 数据从哪里取，可见性由谁证明

[收藏查询](../../../internal/interaction/postgres/read.go#L15)只从 videos 读取 id，已有主键索引。用最新流前 20 个真实 ID 复核，[执行计划](medium.txt)显示：

```text
Index Only Scan using videos_pkey       rows=20 loops=1  Heap Fetches: 2
Index Only Scan using video_favorites_pkey rows=10 loops=1  Heap Fetches: 0
```

虽然值都在索引里，哪些行应当对当前事务可见仍然要单独判断。以关注关系为例，事务 A 在 REPEATABLE READ 下先取得快照。事务 B 删除关系并提交。A 仍应看到它，之后取得新快照的事务 C 则不应看到。旧版本在仍被需要时不能随意移除。

PostgreSQL 的 Heap 元组头保存 xmin、xmax 等信息。简化地讲，前者描述产生版本的事务，后者可能记录删除、更新或锁定。判断还要结合提交状态、快照中的活跃事务、当前命令等，不能只做两个事务号的大小比较。普通 B-tree 索引项提供键和指向 Heap 的 TID，不携带独立完成上述判断的全部信息。

对 Index Only Scan，每个候选 TID 的路径是：

1. 用 TID 找到所属堆页在 Visibility Map 上的 all-visible 位。
2. 位为 1 时直接使用索引里的值。位为 0 时，缺少整页可见的证明，需要去堆里检查版本。未置位不代表该行不可见。
3. all-frozen 是另一个与冻结维护有关的位，索引只读无需等待整页冻结。INCLUDE 可以补齐缺少的列，无法补齐事务可见性证明。

### 只改一行的对照

[SQL](visibility.sql)在一次性容器内建立 15 万条临时关注关系，沿用项目的列和三个索引，省去用户外键。用户 501 有 150 条关系。查询为 SELECT followee_id FROM follows WHERE follower_id=501 ORDER BY followee_id。四次均为 follows_pkey 的 Index Only Scan。[原始输出](visibility.txt)如下。

| 阶段 | 返回行 | Heap Fetches |
|---|---:|---:|
| VACUUM ANALYZE 后 | 150 | 0 |
| 当前事务删除其中一条 | 149 | 104 |
| ROLLBACK 后 | 150 | 104 |
| 再次 VACUUM ANALYZE | 150 | 0 |

一页可以有许多用户关注记录。删除清除了页级证明，命中该页的其他索引项也需要检查。本次的 104 是堆取元组检查次数，不能解释成 104 页或 104 次磁盘 IO。回滚恢复查询结果，不保证立即恢复 VM 位；VACUUM 可重新确认满足条件的页。临时表的缓存显示为 local。具体数字依赖行布局、版本和维护时点，不能把本实验的 104 套到其他表。Medium 的两次回表同样不能单靠计划定位到具体两条视频。

## 2. 有索引为什么走顺序扫描

规划器同时估算启动成本和取完结果的总成本。索引的优势常来自定位少量行、覆盖查询或按顺序提前停止。需要大量分散的堆记录时，索引查找和回表可能比按页顺序读取并过滤更贵。规划也受行数估计、数据物理相关性、部分索引谓词、排序、并行能力与成本参数影响。cost 是规划器单位，不是毫秒。

- 小表：[混合查询](medium.txt)中的 feed_pull_authors 只有 3 行，Seq Scan 命中 1 页，排序使用 25 kB。收藏查询的 favorite_items 甚至为空，loops=10、每次 0 行。当前样本不能代表有大量收藏分类时的成本。
- 大表：[5000 关注的窗口计划](../01-feed/plans/8-1-window.json)在 videos 上做并行 Seq Scan。两个并行 Worker 加上参与执行的主进程，共 3 个参与者，每个平均输出约 133334 行，过滤约 33333 行，合计读取约 50 万条、保留约 40 万条。Hash Join 之后只剩 20002 行。最终 LIMIT 21 在窗口和全局排序之上，无法直接将底层扫描截断到 21。
- 同一个账号的[普通 JOIN](../01-feed/plans/8-1-join.json)使用 videos_latest 按全站时间读 332 条就找到 21 条。可见排序和提早停止的机会可以改变起点。计划反映优化器的选择，不证明未选路径必然更慢。

检查时区分 Index Cond、Filter 和 Join Filter；看实际行数乘 loops、被滤行数、Heap Fetches、缓冲区、排序是否落盘。Bitmap Heap Scan 是另一种折中，可先汇总候选位置再按堆页访问，通常丢失原索引顺序。

## 3. 一条混合 Feed 里的三种 Join

[源码](../../../internal/feed/postgres/read.go#L17)将大 V 拉取和普通作者的收件箱候选用 UNION 合并。[复现 SQL](medium.sql)用快照前 40 个 ID 替代 Redis 的返回，数据库只读，用户编号 10。下面是[真实计划](medium.txt)的缩写。

```text
Limit 21
  Sort (top-N)
    Unique 53
      Sort
        Append
          Nested Loop 13
            Merge Join 3
              Index Only Scan follows_pkey 6
              Sort
                Seq Scan feed_pull_authors 3
            Limit 4.33 × 3
              Index Scan videos_author_timeline
          Hash Join 40
            Index Scan videos_pkey 40
            Hash 150
              Index Only Scan follows_pkey 150
```

### Merge Join：有序求交集

联接条件 f.followee_id = h.author_id。给定 follower_id 后，复合主键 (follower_id,followee_id) 的剩余顺序正好满足左侧需要，右侧 3 行排序后可直接归并。小键一侧向前走，相等时输出，任一侧耗尽即可结束本次内连接。用户有 150 条关注关系，左侧节点只输出 6 条，便找到 3 位头部作者并结束。它不是一个隐含的 LIMIT 6。

若左侧同一个键出现 m 次、右侧 n 次，等值内连接需输出 m×n 对，可能要回看同键分组。已有序时，典型成本为 O(M+N+输出量)，缺少顺序时要计入排序。收藏查询里的 Merge Left Join 还要保留未匹配的视频，它把 20 条视频和 18 个有效收藏计数组合并为 20 行。

### Nested Loop：每个外侧参数驱动一次内侧查找

Merge Join 的 3 位作者成为外侧，内侧按 author_id 探测 videos_author_timeline。每次最多取 21 条，平均实际 4.33 条，最终 13 条。这个例子中的代价近似外侧成本加各次索引查找和候选处理，而非必然 M×N。若内侧反复全扫，才会接近两表相乘。相关 LATERAL 子查询的每组 LIMIT 需要外侧参数。

收藏计划展示了另一种形式：先把当前用户的 10 条收藏关联 Materialize 到内存，再给 20 个视频循环复用。即使没有反复查库，仍有 20×10 次匹配比较，其中 198 次被 Join Filter 排除。LEFT JOIN 会补出无匹配的视频。Materialize 重放同一份输入，Memoize 则按参数缓存不同输入的结果。

### Hash Join：先按连接键建表，再探测

Hash 节点下方是 150 条关注关系，按 followee_id 建哈希表；另一侧以 videos_pkey 取得 40 条候选，逐一用 author_id 探测。1024 个桶、1 个 batch、约 14 kB，没有发生多批哈希分区。哈希冲突后仍要比较实际键。哈希表只用于本次执行，与 Redis 缓存无关。典型等值连接的期望成本为 O(M+N+输出量)，需要先付建表成本；输入过大时可能分批并发生临时 IO。

注意上一讲 5000 人窗口查询的 Hash 节点是 loops=3、每次 5000 行，Parallel Aware=false。各参与者分别构建哈希表；不要因上层有 Gather Merge 就断言共享了一张 Parallel Hash 表。

## 4. 选择与复盘

| 问题 | 优先检查 |
|---|---|
| 外侧实际只有几行吗？内侧有没有按参数直达的索引？ | Nested Loop 的 loops、内侧行数与页数 |
| 等值匹配可否一次构建、反复探测？ | Hash 的输入宽度、估计与实际行数、Batches、临时读写 |
| 两路已经按相同连接键有序吗？能复用后续排序吗？ | Merge Cond、Sort、排序方法与重复键 |
| 只要少量结果，底下能提前停吗？ | Limit 与排序、聚合、窗口之间的节点顺序 |

项目的 Merge() 是候选合并业务方法，Merge Join 是物理连接算法，Gather Merge 是把多个并行执行者的有序输出合成一条流。三者含义不同。SQL 的 INNER/LEFT JOIN 定义保留哪些行，执行计划决定如何得到这些行。

## 复现与参考

- 在本目录副本中运行 `bash lab.sh`。只使用新建无网络 Docker 容器，退出时自动停止，覆盖副本的 visibility.txt。
- 依照[第一讲启动方法](../01-feed/README.md)启动保留的 Medium PostgreSQL，进入本目录执行 `docker exec -i frametide-bench-medium-postgres-1 psql -XAt -U frametide -d bench_medium < medium.sql`。结束后按原方法停止并保留卷。输出末尾的 0、3、150 分别为分类关联、头部作者、当前关注数。
- PostgreSQL 18 官方文档：[Index Only Scan](https://www.postgresql.org/docs/18/indexes-index-only-scans.html)、[Visibility Map](https://www.postgresql.org/docs/18/storage-vm.html)、[规划器](https://www.postgresql.org/docs/18/planner-optimizer.html)、[EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html)。
